package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

func TestRetain(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)

	// age(d) returns a timestamp d days before now.
	age := func(days int) time.Time { return now.Add(-time.Duration(days) * 24 * time.Hour) }

	seed := []*model.Event{
		testEvent("keep:recent-prod", age(10), func(e *model.Event) { e.Env = "prod" }),
		testEvent("del:old-prod", age(200), func(e *model.Event) { e.Env = "prod" }),
		testEvent("keep:recent-unmapped", age(10), func(e *model.Event) { e.Env = "" }),
		testEvent("del:old-unmapped", age(200), func(e *model.Event) { e.Env = "" }),
		testEvent("keep:recent-pr", age(5), func(e *model.Event) { e.Env = "pr-123" }),
		// Older than previewKeep but younger than keep.
		testEvent("del:stale-pr", age(40), func(e *model.Event) {
			e.Env = "pr-124"
			e.Title = "gone pr-124 deploy"
		}),
	}
	for _, ev := range seed {
		if _, _, err := s.Ingest(ctx, ev); err != nil {
			t.Fatalf("Ingest %s: %v", ev.DedupKey, err)
		}
	}

	res, err := s.Retain(ctx, now, 180*24*time.Hour, 30*24*time.Hour, model.Previews{"pr-*"}, nil)
	if err != nil {
		t.Fatalf("Retain: %v", err)
	}
	if res.DeletedNormal != 2 {
		t.Fatalf("DeletedNormal = %d, want 2 (old-prod + old-unmapped)", res.DeletedNormal)
	}
	if res.DeletedPreviews != 1 {
		t.Fatalf("DeletedPreviews = %d, want 1 (stale-pr)", res.DeletedPreviews)
	}

	events, _, err := s.ListEvents(ctx, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	survived := map[string]bool{}
	for _, ev := range events {
		survived[ev.DedupKey] = true
	}
	want := []string{"keep:recent-prod", "keep:recent-unmapped", "keep:recent-pr"}
	if len(survived) != len(want) {
		t.Fatalf("survivors = %v, want %v", keys(survived), want)
	}
	for _, k := range want {
		if !survived[k] {
			t.Fatalf("expected %s to survive; survivors = %v", k, keys(survived))
		}
	}

	// FTS must drop the pruned rows too (events_fts_ad trigger).
	hits, _, err := s.ListEvents(ctx, Filter{Query: "gone"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("FTS still returns a pruned row: %v", hits)
	}
}

// TestRetainWithoutPreviews: without globs there are no previews;
// every row (pr-* included) falls under the single keep window.
func TestRetainWithoutPreviews(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	old := now.Add(-100 * 24 * time.Hour)
	if _, _, err := s.Ingest(ctx, testEvent("pr:old", old, func(e *model.Event) { e.Env = "pr-9" })); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Ingest(ctx, testEvent("prod:new", now, func(e *model.Event) { e.Env = "prod" })); err != nil {
		t.Fatal(err)
	}

	res, err := s.Retain(ctx, now, 90*24*time.Hour, 0, nil, nil)
	if err != nil {
		t.Fatalf("Retain: %v", err)
	}
	if res.DeletedNormal != 1 || res.DeletedPreviews != 0 {
		t.Fatalf("res = %+v, want {DeletedNormal:1 DeletedPreviews:0}", res)
	}
}

func TestRetainRejectsNonPositiveKeep(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.Retain(context.Background(), time.Now(), 0, 0, model.Previews{"pr-*"}, nil); err == nil {
		t.Fatal("Retain with keep=0: want error")
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// Reconciles only say that a commit changed nothing, which few ask for after a while.

func TestRetainReconciles(t *testing.T) {
	s := openTestStore(t)
	now := time.Now()
	for key, days := range map[string]int{"new": 29, "old": 31} {
		for _, kind := range []model.Kind{model.KindReconcile, model.KindDeploy} {
			if _, _, err := s.Ingest(t.Context(), testEvent(key+string(kind), now.AddDate(0, 0, -days), func(e *model.Event) { e.Kind = kind })); err != nil {
				t.Fatal(err)
			}
		}
	}
	res, err := s.Retain(t.Context(), now, 180*24*time.Hour, 0, model.Previews{"pr-*"}, nil)
	if err != nil || res.DeletedNormal != 1 {
		t.Errorf("%+v, %v", res, err)
	}
	left, _, err := s.ListEvents(t.Context(), Filter{Kinds: []string{"reconcile", "deploy"}})
	if err != nil || len(left) != 3 {
		t.Errorf("%+v, %v", left, err)
	}
}

func TestCompleteSince(t *testing.T) {
	s := openTestStore(t)
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	day := func(n int) time.Time { return now.AddDate(0, 0, -n) }
	needed := map[string]bool{}
	for _, days := range []int{300, 200, 40, 10} {
		ev := testEvent(fmt.Sprint(days), day(days), func(e *model.Event) { e.Kind = model.KindDeploy })
		if _, _, err := s.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
		needed[ev.ID] = days == 300
	}
	check := func(why string, since, oldest time.Time) {
		t.Helper()
		if got, err := s.CompleteSince(t.Context()); err != nil || !got.Equal(since) {
			t.Errorf("%s: complete since %v, %v", why, got, err)
		}
		if r, err := s.Doctor(t.Context(), now); err != nil || r.OldestEvent == nil || !r.OldestEvent.Equal(oldest) {
			t.Errorf("%s: %+v, %v", why, r, err)
		}
	}
	retain := func(days int) {
		t.Helper()
		if _, err := s.Retain(t.Context(), now, now.Sub(day(days)), 0, nil, needed); err != nil {
			t.Fatal(err)
		}
	}
	check("all is there", time.Time{}, day(300))
	retain(250) // the oldest is needed
	check("nothing was deleted", time.Time{}, day(300))
	retain(100)
	check("one was deleted", day(100), day(40))
	if _, _, err := s.Ingest(t.Context(), testEvent("late", day(160))); err != nil {
		t.Fatal(err)
	}
	retain(150)
	check("more is kept from now on", day(100), day(40))
	retain(5)
	check("only what is needed is left", day(5), day(300))
}

// Whatever is left after an error, the ledger must not say that something runs which was
// removed.
func TestRetainOldestFirst(t *testing.T) {
	testdb.NeedsSQLite(t) // for the trigger
	s := openTestStore(t)
	now := time.Now().UTC()
	const n = 2 * retainPage
	for i := range n {
		if _, _, err := s.Ingest(t.Context(), testEvent(fmt.Sprintf("%04d", i), now.Add(-time.Duration(1000+(i*7)%n)*time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	// It stops at one that is in the second half.
	if _, err := s.writeDB.Exec(`CREATE TRIGGER stop BEFORE DELETE ON events WHEN OLD.dedup_key = '0001' BEGIN SELECT RAISE(ABORT, 'stop'); END`); err != nil {
		t.Fatal(err)
	}
	res, err := s.Retain(t.Context(), now, time.Hour, 0, nil, nil)
	if err == nil {
		t.Fatalf("%+v", res)
	}
	var left int
	var oldest string
	if err := s.readDB.QueryRow(`SELECT COUNT(*), MIN(ts) FROM events`).Scan(&left, &oldest); err != nil {
		t.Fatal(err)
	}
	if want := model.FormatTS(now.Add(-time.Duration(1000+retainPage-1) * time.Hour)); left != retainPage || oldest != want {
		t.Errorf("%d left, the oldest from %s, want %s", left, oldest, want)
	}
}

func TestWhenTheLedgerBegan(t *testing.T) {
	s := openTestStore(t)
	if at, err := s.Began(t.Context()); err != nil || time.Since(at) > time.Minute {
		t.Errorf("empty: %v, %v", at, err)
	}
	first := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	for i, key := range []string{"b", "a", "c"} { // what happened first needn't arrive first
		if _, _, err := s.Ingest(t.Context(), testEvent(key, first.AddDate(0, 0, -i), func(e *model.Event) { e.IngestedAt = first.Add(time.Duration(i) * time.Hour) })); err != nil {
			t.Fatal(err)
		}
	}
	if at, err := s.Began(t.Context()); err != nil || !at.Equal(first) {
		t.Errorf("%v, %v", at, err)
	}
}
