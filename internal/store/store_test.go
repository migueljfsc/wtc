package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Connect(testdb.New(t))
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

func testEvent(dedupKey string, ts time.Time, mutate ...func(*model.Event)) *model.Event {
	ev := &model.Event{
		ID:         model.NewID(),
		TS:         ts,
		IngestedAt: time.Now().UTC(),
		Source:     model.SourceGeneric,
		Kind:       model.KindManual,
		Status:     model.StatusUnknown,
		Env:        "dev",
		Service:    "api",
		Title:      "test event",
		DedupKey:   dedupKey,
	}
	for _, m := range mutate {
		m(ev)
	}
	return ev
}

func TestIngestAndList(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	ev := testEvent("t:1", now)
	id, deduped, err := s.Ingest(ctx, ev)
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if deduped {
		t.Fatal("first ingest must not be deduped")
	}
	if id != ev.ID {
		t.Fatalf("id = %s, want %s", id, ev.ID)
	}

	events, cursor, err := s.ListEvents(ctx, Filter{})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(events) != 1 || cursor != "" {
		t.Fatalf("got %d events, cursor %q; want 1 event, empty cursor", len(events), cursor)
	}
	got := events[0]
	if got.Title != "test event" || got.Env != "dev" || got.Service != "api" {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
	if !got.TS.Equal(now.Truncate(time.Millisecond)) {
		t.Fatalf("ts = %v, want %v (ms precision)", got.TS, now.Truncate(time.Millisecond))
	}
}

// Every database takes what passes the validation.
func TestLongestNames(t *testing.T) {
	s := openTestStore(t)
	name := strings.Repeat("ñame", 128)
	ev := testEvent(strings.Repeat("këy/", 192), time.Now(), func(e *model.Event) {
		e.Env, e.Cluster, e.Namespace, e.Service = name, name, name, name
		e.Repo, e.Owner, e.Actor, e.Ref = name, name, name, name
		e.Places = []model.Place{{Env: "prod", Service: name}}
		e.Title, e.Artifact, e.Payload = strings.Repeat("🚀 ", 10_000), strings.Repeat("registry/image:1 ", 10_000), `{"a":"`+strings.Repeat("🚀", 300_000)+`"}`
	})
	if _, _, err := s.Ingest(t.Context(), ev); err != nil {
		t.Fatal(err)
	}
	for _, f := range []Filter{{Repos: []string{name}}, {Services: []string{name}}, {Envs: []string{"prod"}, Services: []string{name}}} {
		got, _, err := s.ListEvents(t.Context(), f)
		if err != nil || len(got) != 1 {
			t.Fatalf("%d events (%v), want 1", len(got), err)
		}
		if e := got[0]; e.DedupKey != ev.DedupKey || e.Title != ev.Title || e.Artifact != ev.Artifact || e.Payload != ev.Payload {
			t.Error("not stored as it came")
		}
	}
}

func TestIngestValidates(t *testing.T) {
	s := openTestStore(t)
	ev := testEvent("t:bad", time.Now(), func(e *model.Event) { e.Kind = "nope" })
	if _, _, err := s.Ingest(context.Background(), ev); err == nil {
		t.Fatal("Ingest with invalid kind: want error")
	}
}

func TestDedupUpsertLifecycle(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Now().UTC()

	started := testEvent("gh:run:org/app:1:1", base, func(e *model.Event) {
		e.Status = model.StatusStarted
		e.Title = "build #1 started"
	})
	firstID, deduped, err := s.Ingest(ctx, started)
	if err != nil || deduped {
		t.Fatalf("started: err=%v deduped=%v", err, deduped)
	}

	// Same logical change completes: must update the SAME row. The
	// completion omits env/payload — merge semantics must keep the earlier
	// values, and its non-empty ref must enrich the row.
	dur := int64(90_000)
	completed := testEvent("gh:run:org/app:1:1", base.Add(90*time.Second), func(e *model.Event) {
		e.Status = model.StatusSucceeded
		e.Title = "build #1 succeeded"
		e.DurationMS = &dur
		e.Env = "" // later event lacks env: must not blank the stored one
		e.Ref = "abc1234"
	})
	secondID, deduped, err := s.Ingest(ctx, completed)
	if err != nil {
		t.Fatalf("completed: %v", err)
	}
	if !deduped || secondID != firstID {
		t.Fatalf("completed: deduped=%v id=%s, want dedup onto %s", deduped, secondID, firstID)
	}

	// Late-arriving "started" must NOT regress the terminal row.
	late := testEvent("gh:run:org/app:1:1", base, func(e *model.Event) {
		e.Status = model.StatusStarted
		e.Title = "late replay"
	})
	if _, _, err := s.Ingest(ctx, late); err != nil {
		t.Fatalf("late started: %v", err)
	}

	events, _, err := s.ListEvents(ctx, Filter{})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d rows, want exactly 1 (upsert, not insert-per-transition)", len(events))
	}
	got := events[0]
	if got.Status != model.StatusSucceeded || got.Title != "build #1 succeeded" {
		t.Fatalf("row regressed: status=%s title=%q", got.Status, got.Title)
	}
	if got.DurationMS == nil || *got.DurationMS != dur {
		t.Fatalf("duration_ms = %v, want %d", got.DurationMS, dur)
	}
	if got.Env != "dev" {
		t.Fatalf("env = %q, want %q — completion without env must not blank it", got.Env, "dev")
	}
	if got.Ref != "abc1234" {
		t.Fatalf("ref = %q, want abc1234 — completion's ref must enrich the row", got.Ref)
	}
}

func TestUpsertMergePreservesPayload(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Now().UTC()

	started := testEvent("gh:run:org/app:2:1", base, func(e *model.Event) {
		e.Status = model.StatusStarted
		e.Payload = `{"artifacts":["reg/app:sha-abc1234"]}`
	})
	if _, _, err := s.Ingest(ctx, started); err != nil {
		t.Fatal(err)
	}

	// Completion carries no payload: the artifact list must survive (the
	// tag↔sha join for `wtc where` depends on it).
	completed := testEvent("gh:run:org/app:2:1", base.Add(time.Minute), func(e *model.Event) {
		e.Status = model.StatusSucceeded
	})
	if _, _, err := s.Ingest(ctx, completed); err != nil {
		t.Fatal(err)
	}

	events, _, err := s.ListEvents(ctx, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d rows, want 1", len(events))
	}
	if events[0].Payload != `{"artifacts":["reg/app:sha-abc1234"]}` {
		t.Fatalf("payload = %q — completion without payload must not destroy it", events[0].Payload)
	}
	if events[0].Status != model.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", events[0].Status)
	}
}

// The number in the title of an alert is the one that set it off, not the last one before
// it was over. Other events are called what their source calls them in the end.
func TestTitleOfAnAlertStays(t *testing.T) {
	s := openTestStore(t)
	for k, want := range map[model.Kind]string{model.KindAlert: "7% fail", model.KindDeploy: "6% fail"} {
		var id string
		for _, now := range []struct {
			status model.Status
			title  string
		}{{model.StatusStarted, "7% fail"}, {model.StatusSucceeded, "6% fail"}} {
			var err error
			if id, _, err = s.Ingest(t.Context(), testEvent(string(k), time.Now(), kind(k), status(now.status), func(e *model.Event) { e.Title = now.title })); err != nil {
				t.Fatal(err)
			}
		}
		if e, err := s.EventByID(t.Context(), id); err != nil || e.Title != want || e.Status != model.StatusSucceeded {
			t.Errorf("%s: %+v, %v", k, e, err)
		}
	}
}

func TestUpsertStrictRankNoEqualRankFlip(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Now().UTC()

	succeeded := testEvent("gh:run:org/app:3:1", base.Add(time.Minute), func(e *model.Event) {
		e.Status = model.StatusSucceeded
		e.Title = "deploy succeeded"
	})
	if _, _, err := s.Ingest(ctx, succeeded); err != nil {
		t.Fatal(err)
	}

	// A stale equal-rank terminal event redelivered later must NOT flip the
	// row or move ts backward (SPEC §1: only when the incoming status
	// OUTRANKS the stored one).
	staleFailed := testEvent("gh:run:org/app:3:1", base, func(e *model.Event) {
		e.Status = model.StatusFailed
		e.Title = "deploy failed"
	})
	_, deduped, err := s.Ingest(ctx, staleFailed)
	if err != nil {
		t.Fatal(err)
	}
	if !deduped {
		t.Fatal("stale terminal event must dedup onto the existing row")
	}

	events, _, err := s.ListEvents(ctx, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d rows, want 1", len(events))
	}
	if events[0].Status != model.StatusSucceeded || events[0].Title != "deploy succeeded" {
		t.Fatalf("equal-rank replay flipped the row: status=%s title=%q", events[0].Status, events[0].Title)
	}
}

func TestIngestAfterCloseAndConcurrentClose(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "wtc.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Hammer Ingest from several goroutines while Close runs: must not
	// panic (send on closed channel); late calls get ErrStoreClosed.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := range 50 {
				ev := testEvent(fmt.Sprintf("race:%d:%d", n, j), time.Now().UTC())
				if _, _, err := s.Ingest(ctx, ev); err != nil && !errors.Is(err, ErrStoreClosed) {
					t.Errorf("Ingest: unexpected error %v", err)
					return
				}
			}
		}(i)
	}
	time.Sleep(2 * time.Millisecond) // let some ingests land first
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	wg.Wait()

	if _, _, err := s.Ingest(ctx, testEvent("race:after", time.Now().UTC())); !errors.Is(err, ErrStoreClosed) {
		t.Fatalf("Ingest after Close = %v, want ErrStoreClosed", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close must be idempotent, got %v", err)
	}
}

func TestListFilters(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)

	seed := []*model.Event{
		testEvent("f:1", base, func(e *model.Event) { e.Env = "prod"; e.Kind = model.KindDeploy; e.Service = "api" }),
		testEvent("f:2", base.Add(time.Hour), func(e *model.Event) {
			e.Env = "dev"
			e.Kind = model.KindBuild
			e.Service = "api"
			e.Source = model.SourceGitHub
		}),
		testEvent("f:3", base.Add(2*time.Hour), func(e *model.Event) {
			e.Env = "prod"
			e.Kind = model.KindDeploy
			e.Service = "web"
			e.Status = model.StatusFailed
		}),
	}
	for _, ev := range seed {
		if _, _, err := s.Ingest(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name   string
		filter Filter
		want   []string // dedup keys, newest first
	}{
		{"all", Filter{}, []string{"f:3", "f:2", "f:1"}},
		{"env", Filter{Envs: []string{"prod"}}, []string{"f:3", "f:1"}},
		{"kind", Filter{Kinds: []string{"build"}}, []string{"f:2"}},
		{"service", Filter{Services: []string{"api"}}, []string{"f:2", "f:1"}},
		{"status", Filter{Statuses: []string{"failed"}}, []string{"f:3"}},
		{"env OR-set", Filter{Envs: []string{"prod", "dev"}}, []string{"f:3", "f:2", "f:1"}},
		{"since", Filter{Since: base.Add(30 * time.Minute)}, []string{"f:3", "f:2"}},
		{"until", Filter{Until: base.Add(30 * time.Minute)}, []string{"f:1"}},
		{"combo", Filter{Envs: []string{"prod"}, Since: base.Add(time.Hour)}, []string{"f:3"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, _, err := s.ListEvents(ctx, tt.filter)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, ev := range events {
				got = append(got, ev.DedupKey)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("got %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// Git hosts tell twice of a pull request that was merged: as such, and as a commit. The
// commit is only listed when it says something that the other doesn't.
func TestMergedPullRequestIsListedOnce(t *testing.T) {
	const sha, other = "aaa1111aaa1111aaa1111aaa1111aaa1111aaaa", "bbb2222bbb2222bbb2222bbb2222bbb2222bbbb"
	base := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	commit := func(set func(*model.Event)) *model.Event {
		return testEvent("push", base, func(e *model.Event) {
			e.Source, e.Kind, e.Ref, e.Repo, e.Actor, e.Env = model.SourceGitHub, model.KindPush, sha, "acme/api", "alice", ""
			set(e)
		})
	}
	merge := func(set func(*model.Event)) *model.Event {
		return testEvent("merge", base.Add(time.Second), func(e *model.Event) {
			e.Source, e.Kind, e.Ref, e.Repo, e.Actor, e.Env = model.SourceGitHub, model.KindMerge, sha, "acme/api", "bob", ""
			set(e)
		})
	}
	same := func(*model.Event) {}
	inProd := func(e *model.Event) { e.Env, e.Service = "prod", "api" }
	places := func(e *model.Event) {
		e.Places = []model.Place{{Env: "prod", Service: "api"}, {Env: "staging", Service: "api"}}
	}
	kinds := func(k ...model.Kind) Filter {
		var f Filter
		for _, k := range k {
			f.Kinds = append(f.Kinds, string(k))
		}
		return f
	}
	for name, tt := range map[string]struct {
		commit, merge *model.Event
		filter        Filter
		want          []string
	}{
		"both":                                {commit(same), merge(same), Filter{}, []string{"merge"}},
		"the pull request says env":           {commit(same), merge(inProd), Filter{}, []string{"merge"}},
		"both say env":                        {commit(inProd), merge(inProd), Filter{Envs: []string{"prod"}}, []string{"merge"}},
		"several envs":                        {commit(places), merge(places), Filter{Envs: []string{"prod"}}, []string{"merge"}},
		"only the commit says env":            {commit(inProd), merge(same), Filter{}, []string{"merge", "push"}},
		"only it says several":                {commit(places), merge(same), Filter{}, []string{"merge", "push"}},
		"another commit":                      {commit(func(e *model.Event) { e.Ref = other }), merge(same), Filter{}, []string{"merge", "push"}},
		"in another repo":                     {commit(func(e *model.Event) { e.Repo = "acme/fork" }), merge(same), Filter{}, []string{"merge", "push"}},
		"no commit":                           {commit(func(e *model.Event) { e.Ref = "" }), merge(func(e *model.Event) { e.Ref = "" }), Filter{}, []string{"merge", "push"}},
		"made by Flux":                        {commit(same), merge(func(e *model.Event) { e.Source, e.Kind, e.Ref, e.Repo = model.SourceFlux, model.KindPush, sha[:7], "" }), Filter{}, []string{"merge"}},
		"asked for commits":                   {commit(same), merge(same), kinds(model.KindPush), []string{"push"}},
		"asked for commits and builds":        {commit(same), merge(same), kinds(model.KindPush, model.KindBuild), []string{"push"}},
		"asked for commits and pull requests": {commit(same), merge(same), kinds(model.KindMerge, model.KindPush), []string{"merge"}},
		"asked for who wrote it":              {commit(same), merge(same), Filter{Actors: []string{"alice"}}, []string{"push"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := openTestStore(t)
			for _, e := range []*model.Event{tt.commit, tt.merge} {
				if _, _, err := s.Ingest(t.Context(), e); err != nil {
					t.Fatal(err)
				}
			}
			keys := func(events []model.Event, err error) []string {
				if err != nil {
					t.Fatal(err)
				}
				out := []string{}
				for _, e := range events {
					out = append(out, e.DedupKey)
				}
				slices.Sort(out)
				return out
			}
			events, _, err := s.ListEvents(t.Context(), tt.filter)
			if got := keys(events, err); !slices.Equal(got, tt.want) {
				t.Errorf("listed %q, want %q", got, tt.want)
			}
			if name == "both" {
				if got := keys(s.EventsInWindow(t.Context(), base.Add(-time.Hour), time.Time{}, nil)); !slices.Equal(got, tt.want) {
					t.Errorf("in the window there are %q, want %q", got, tt.want)
				}
			}
		})
	}
}

func TestCursorPagination(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)

	const total = 7
	for i := range total {
		ev := testEvent(
			"p:"+string(rune('a'+i)),
			base.Add(time.Duration(i)*time.Minute),
		)
		if _, _, err := s.Ingest(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	var seen []string
	cursor := ""
	pages := 0
	for {
		events, next, err := s.ListEvents(ctx, Filter{Limit: 3, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			seen = append(seen, ev.DedupKey)
		}
		pages++
		if next == "" {
			break
		}
		cursor = next
		if pages > 5 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(seen) != total {
		t.Fatalf("paginated %d events, want %d (no dupes/gaps): %v", len(seen), total, seen)
	}
	for i := 1; i < len(seen); i++ {
		if seen[i-1] <= seen[i] { // keys p:a..p:g were inserted oldest-first
			t.Fatalf("order violated at %d: %v", i, seen)
		}
	}
	if pages != 3 {
		t.Fatalf("pages = %d, want 3 (3+3+1)", pages)
	}
}

func TestFullTextSearch(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)

	seed := []*model.Event{
		testEvent("q:1", base, func(e *model.Event) {
			e.Title = "rotated payments database credentials"
			e.Service = "payments-api"
		}),
		testEvent("q:2", base.Add(time.Minute), func(e *model.Event) {
			e.Title = "deploy web frontend 🚀"
			e.Service = "web"
			e.Actor = "alice"
		}),
		testEvent("q:3", base.Add(2*time.Minute), func(e *model.Event) {
			e.Title = "bump image"
			e.Artifact = "reg/payments-api:sha-abc1234"
		}),
		testEvent("q:4", base.Add(3*time.Minute), func(e *model.Event) {
			e.Title = "reconcile"
			e.Ref = "deadbeef1234567890"
			e.Env = "canary"
		}),
	}
	for _, ev := range seed {
		if _, _, err := s.Ingest(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		q    string
		want []string
	}{
		{"payments", []string{"q:3", "q:1"}}, // title + artifact, prefix-tokenized
		{"alice", []string{"q:2"}},
		{"credentials", []string{"q:1"}},
		{"rot", []string{"q:1"}}, // prefix match
		{"WEB Deploy", []string{"q:2"}},
		{"%", nil},
		{"🎉", nil},
		{"deadbeef", []string{"q:4"}}, // ref (sha) search
		{"canary", []string{"q:4"}},   // env search
		{"nosuchterm", nil},
		{`weird"quote`, nil}, // FTS metachars must not error
	}
	for _, tt := range tests {
		t.Run(tt.q, func(t *testing.T) {
			events, _, err := s.ListEvents(ctx, Filter{Query: tt.q})
			if err != nil {
				t.Fatalf("ListEvents(q=%q): %v", tt.q, err)
			}
			var got []string
			for _, ev := range events {
				got = append(got, ev.DedupKey)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("got %v, want %v", got, tt.want)
				}
			}
		})
	}

	// Upsert keeps the index in sync (UPDATE trigger).
	upd := testEvent("q:1", base.Add(3*time.Minute), func(e *model.Event) {
		e.Status = model.StatusSucceeded
		e.Title = "renamed to billing creds rotation"
	})
	if _, _, err := s.Ingest(ctx, upd); err != nil {
		t.Fatal(err)
	}
	events, _, _ := s.ListEvents(ctx, Filter{Query: "billing"})
	if len(events) != 1 || events[0].DedupKey != "q:1" {
		t.Fatalf("post-update search failed: %v", events)
	}
	events, _, _ = s.ListEvents(ctx, Filter{Query: "credentials"})
	if len(events) != 0 {
		t.Fatalf("stale index entry survived update: %v", events)
	}
}

func TestMigrationsIdempotent(t *testing.T) {
	backend, address := testdb.New(t)
	s1, err := Connect(backend, address)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s1.Ingest(context.Background(), testEvent("m:1", time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}

	// Re-open: migrations must not re-apply, data must survive.
	s2, err := Connect(backend, address)
	if err != nil {
		t.Fatalf("re-open: %v", err)
	}
	defer func() { _ = s2.Close() }()
	events, _, err := s2.ListEvents(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events after re-open, want 1", len(events))
	}
}

// MySQL keeps the tables of a migration that didn't get to its end.
func TestInterruptedMigration(t *testing.T) {
	backend, address := testdb.New(t)
	if dialect(backend) != dialectMySQL {
		t.Skip("the others undo all of it")
	}
	s, err := Connect(backend, address)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DROP TABLE flux_releases`, `DELETE FROM schema_migrations`} {
		if _, err := s.writeDB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Connect(backend, address); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.SaveRelease(t.Context(), model.Release{Cluster: "prod", Namespace: "apps", Name: "api"}); err != nil {
		t.Error(err)
	}
}

// TestNotifyFuncTransitions exercises the notify hook contract: fire on new rows
// and status-changing upserts with the post-merge row; stay silent on
// rank-suppressed redeliveries.
// A migration that is under way is in the list, and one that had nothing to do isn't.
func TestTurnsOutToBeNothing(t *testing.T) {
	s := openTestStore(t)
	notified := 0
	s.OnChange(func(model.Event, bool) { notified++ })
	sub := s.Subscribe()
	defer s.Unsubscribe(sub)

	at := time.Now().UTC()
	run := func(kind model.Kind, status model.Status) model.Event {
		t.Helper()
		if _, _, err := s.Ingest(t.Context(), testEvent("local:1", at, func(e *model.Event) { e.Kind, e.Status = kind, status })); err != nil {
			t.Fatal(err)
		}
		events, _, err := s.ListEvents(t.Context(), Filter{Kinds: []string{"schema_change", "reconcile"}})
		if err != nil || len(events) != 1 {
			t.Fatalf("%d events (%v)", len(events), err)
		}
		return events[0]
	}
	run(model.KindSchemaChange, model.StatusStarted)
	if e := run(model.KindReconcile, model.StatusSucceeded); e.Kind != model.KindReconcile || e.Status != model.StatusSucceeded {
		t.Errorf("ended as %s %s", e.Kind, e.Status)
	}
	if e := run(model.KindSchemaChange, model.StatusSucceeded); e.Kind != model.KindReconcile {
		t.Errorf("a repeated delivery makes it a %s", e.Kind)
	}
	for _, want := range []model.Kind{model.KindSchemaChange, model.KindReconcile} {
		select {
		case e := <-sub:
			if e.Kind != want {
				t.Errorf("live views hear about a %s, want %s", e.Kind, want)
			}
		default:
			t.Errorf("live views don't hear that it is a %s", want)
		}
	}
	if notified != 1 {
		t.Errorf("%d notifications, want that of the start alone", notified)
	}
}

func TestNotifyFuncTransitions(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Now().UTC()

	type call struct {
		ev           model.Event
		transitioned bool
	}
	var calls []call
	s.OnChange(func(ev model.Event, transitioned bool) {
		calls = append(calls, call{ev: ev, transitioned: transitioned})
	})

	started := testEvent("gh:run:org/app:9:1", base, func(e *model.Event) {
		e.Status = model.StatusStarted
		e.Payload = `{"raw":"body"}`
	})
	if _, _, err := s.Ingest(ctx, started); err != nil {
		t.Fatalf("started: %v", err)
	}
	if len(calls) != 1 || calls[0].transitioned {
		t.Fatalf("after new row: calls=%d transitioned=%v, want 1 new-row call", len(calls), calls[0].transitioned)
	}
	if calls[0].ev.Status != model.StatusStarted || calls[0].ev.ID != started.ID {
		t.Fatalf("new-row call = %+v, want started/%s", calls[0].ev, started.ID)
	}
	if calls[0].ev.Payload != "" {
		t.Fatal("notify payload must be omitted (bounded queue carries no raw bodies)")
	}

	// Completion transitions the SAME row; it omits env, so the notified
	// event must carry the merged env from the started row.
	completed := testEvent("gh:run:org/app:9:1", base.Add(time.Minute), func(e *model.Event) {
		e.Status = model.StatusFailed
		e.Env = ""
	})
	if _, _, err := s.Ingest(ctx, completed); err != nil {
		t.Fatalf("completed: %v", err)
	}
	if len(calls) != 2 || !calls[1].transitioned {
		t.Fatalf("after transition: calls=%d, want a transitioned call", len(calls))
	}
	if calls[1].ev.Status != model.StatusFailed || calls[1].ev.ID != started.ID {
		t.Fatalf("transition call = status %s id %s, want failed/%s", calls[1].ev.Status, calls[1].ev.ID, started.ID)
	}
	if calls[1].ev.Env != "dev" {
		t.Fatalf("transition env = %q, want merged %q", calls[1].ev.Env, "dev")
	}

	// Redelivery of the failed payload: rank-suppressed, must NOT re-notify.
	redelivered := testEvent("gh:run:org/app:9:1", base.Add(time.Minute), func(e *model.Event) {
		e.Status = model.StatusFailed
	})
	if _, deduped, err := s.Ingest(ctx, redelivered); err != nil || !deduped {
		t.Fatalf("redelivery: err=%v deduped=%v", err, deduped)
	}
	if len(calls) != 2 {
		t.Fatalf("redelivery re-notified: %d calls, want 2", len(calls))
	}
}

func TestLatestKey(t *testing.T) {
	s := openTestStore(t)
	start := time.Date(2026, 7, 13, 20, 0, 0, 0, time.UTC)
	ids := map[string]string{}
	for i, key := range []string{
		"flux:dev:Kustomization/f/shop:main@sha1:aaa:ok",
		"flux:dev:Kustomization/f/shop:main@sha1:bbb:ok:2026-07-13T20:01:00Z",
		"flux:dev:Kustomization/f/shop-api:main@sha1:ccc:ok",
		"flux:Dev:Kustomization/f/shop:main@sha1:ddd:ok",
		"flux:dev:Kustomization/f/shop:main@sha1:eee:ok",
	} {
		id, _, err := s.Ingest(t.Context(), testEvent(key, start.Add(time.Duration(i)*time.Minute)))
		if err != nil {
			t.Fatal(err)
		}
		ids[key] = id
	}
	for minute, want := range map[int]string{
		-1: "",
		0:  "flux:dev:Kustomization/f/shop:main@sha1:aaa:ok",
		3:  "flux:dev:Kustomization/f/shop:main@sha1:bbb:ok:2026-07-13T20:01:00Z",
		9:  "flux:dev:Kustomization/f/shop:main@sha1:eee:ok",
	} {
		e, err := s.LatestByKey(t.Context(), "flux:dev:Kustomization/f/shop:", start.Add(time.Duration(minute)*time.Minute))
		if err != nil || (e == nil) != (want == "") || e != nil && (e.DedupKey != want || e.ID != ids[want]) {
			t.Errorf("minute %d: %+v, %v, want %q", minute, e, err, want)
		}
	}
	for minute, want := range map[int]string{
		0: "flux:dev:Kustomization/f/shop:main@sha1:aaa:ok",
		2: "flux:dev:Kustomization/f/shop-api:main@sha1:ccc:ok",
		5: "",
	} {
		e, err := s.FirstByKey(t.Context(), "flux:dev:Kustomization/f/", start.Add(time.Duration(minute)*time.Minute))
		if err != nil || (e == nil) != (want == "") || e != nil && e.DedupKey != want {
			t.Errorf("from minute %d: %+v, %v, want %q", minute, e, err, want)
		}
	}
}

// More spans than fit in one query, all of them about the same deploys.
func TestDeploysIn(t *testing.T) {
	s, ctx, now := openTestStore(t), context.Background(), time.Now().UTC().Truncate(time.Second)
	for i, title := range []string{"second", "first"} {
		if _, _, err := s.Ingest(ctx, testEvent(title, now.Add(-time.Duration(i)*time.Minute), func(e *model.Event) {
			e.Kind, e.Env, e.Service, e.Title = model.KindDeploy, "prod", "api", title
		})); err != nil {
			t.Fatal(err)
		}
	}
	spans := make([]Span, spanBatch+1)
	for i := range spans {
		spans[i] = Span{Env: "prod", Service: "api", From: now.Add(-time.Hour), To: now}
	}
	got, err := s.DeploysIn(ctx, spans)
	if err != nil || len(got) != 2 || got[0].Title != "first" || got[1].Title != "second" {
		t.Errorf("got %+v (%v), want each deploy once, oldest first", got, err)
	}
}
