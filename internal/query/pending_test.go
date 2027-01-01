package query

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// history builds a ledger of acme/api, hours before now.
type history struct {
	t  *testing.T
	st *store.Store
}

var pnow = time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)

// What people read has local times.
func init() { time.Local = time.UTC }

func newHistory(t *testing.T) history {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	h := history{t, st}
	t.Cleanup(func() {
		h.agree()
		_ = st.Close()
	})
	return h
}

// sha40 makes a full sha out of a short one.
func sha40(s string) string { return s + strings.Repeat("0", 40-len(s)) }

func (h history) put(name string, hours float64, kind model.Kind, mut func(*model.Event)) {
	h.t.Helper()
	ev := &model.Event{
		ID: model.NewID(), TS: pnow.Add(-time.Duration(hours * float64(time.Hour))), IngestedAt: pnow,
		Source: model.SourceGitHub, Kind: kind, Status: model.StatusSucceeded, Repo: "acme/api",
		Title: name, DedupKey: name,
	}
	if mut != nil {
		mut(ev)
	}
	if _, _, err := h.st.Ingest(context.Background(), ev); err != nil {
		h.t.Fatalf("store %s: %v", name, err)
	}
}

func (h history) pr(number, title, actor, sha string, hours float64, muts ...func(*model.Event)) {
	h.put("PR #"+number+" merged: "+title, hours, model.KindMerge, func(e *model.Event) {
		e.Actor, e.Ref, e.URL = actor, sha40(sha), "https://github.com/acme/api/pull/"+number
		for _, m := range muts {
			m(e)
		}
	})
}

// A change to the version of something else is none of an application.
func TestPendingLeavesOutOtherVersions(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 50)
	h.pr("2", "Bump postgres", "bob", "ccc3333", 40, func(e *model.Event) {
		e.Payload = `{"image_bumps":[{"file":"db/values.yaml","old":"16.1","new":"16.2"}]}`
	})
	h.pr("3", "Sort orders", "alice", "bbb2222", 30)
	h.deploy("api", "prod", "aaa1111", 45)
	h.deploy("api", "staging", "bbb2222", 25)
	r := h.pending(store.AggScope{})
	if len(r.Services) != 1 || !slices.Equal(numbers(r.Services[0]), []string{"#3"}) {
		t.Errorf("%+v", r.Services)
	}
}

// Whatever part of a repo's commits was read already, the rest is read when it is asked for.
func TestPendingReadsMoreCommits(t *testing.T) {
	h := newHistory(t)
	for i := range 6 {
		h.pr(fmt.Sprint(i+1), "change", "alice", fmt.Sprintf("aaa000%d", i+1), 60-10*float64(i), func(e *model.Event) { e.Repo = "acme/api" })
	}
	p := &pending{ctx: t.Context(), st: h.st, repos: map[string]*stretch{}, from: newOrigins(h.resolver(), nil)}
	for _, c := range []struct {
		since, until float64
		want         int
	}{{40, 30, 2}, {35, 25, 1}, {60, 30, 4}, {40, 10, 4}, {10, 60, 6}} {
		got, err := p.window("acme/api", pnow.Add(-time.Duration(c.since)*time.Hour), pnow.Add(-time.Duration(c.until)*time.Hour))
		if err != nil || len(got) != c.want {
			t.Errorf("%v to %v: %d events, want %d, %v", c.since, c.until, len(got), c.want, err)
		}
	}
}

func (h history) deploy(svc, env, sha string, hours float64, muts ...func(*model.Event)) {
	h.put(svc+env+sha+time.Duration(hours*float64(time.Hour)).String(), hours, model.KindDeploy, func(e *model.Event) {
		e.Source, e.Service, e.Env, e.Repo = model.SourceFlux, svc, env, ""
		e.Artifact = "ghcr.io/acme/" + svc + ":sha-" + sha
		for _, m := range muts {
			m(e)
		}
	})
}

// resolver knows the git tags of the ledger, as the server does.
func (h history) resolver() *normalize.TagResolver {
	h.t.Helper()
	tags, err := h.st.GitTags(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return resolver(h.t).With(normalize.NewReleases(tags, func(model.GitTag) string { return "" }))
}

// tag names a commit of acme/api.
func (h history) tag(name, sha string) {
	h.t.Helper()
	if _, err := h.st.SaveGitTags(h.t.Context(), []model.GitTag{{Source: model.SourceGitHub, Repo: "acme/api", Name: name, Commit: sha40(sha)}}); err != nil {
		h.t.Fatal(err)
	}
}

func (h history) pending(scope store.AggScope) *PendingReport {
	h.t.Helper()
	r, err := Pending(context.Background(), h.st, h.resolver(), PendingInput{From: "staging", To: "prod", Now: pnow, Scope: scope})
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h history) only() PendingService {
	h.t.Helper()
	r := h.pending(store.AggScope{})
	if len(r.Services) != 1 {
		h.t.Fatalf("%d services: %+v", len(r.Services), r)
	}
	return r.Services[0]
}

func numbers(s PendingService) []string {
	out := []string{}
	for _, c := range s.Changes {
		out = append(out, c.Number)
	}
	return out
}

func service(name string) func(*model.Event) { return func(e *model.Event) { e.Service = name } }

const bump = `{"image_bumps":[{"file":"overlays/prod/kustomization.yaml","old":"sha-0000000","new":"sha-aaa1111"}]}`

func TestPendingListsWhatWasMergedBetween(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "old", "zoe", "0001111", 90)
	h.pr("2", "in prod", "alice", "aaa1111", 80)
	h.pr("3", "feat: rate limit", "bob", "bbb2222", 30)
	h.pr("4", "promote api", "bob", "ccc3333", 25, func(e *model.Event) { e.Payload = bump })
	h.pr("5", "fix: round tax", "alice", "ddd4444", 10)
	h.put("fix: round tax (#5)", 10, model.KindPush, func(e *model.Event) { e.Ref = sha40("ddd4444") })
	h.pr("6", "after staging", "zoe", "eee5555", 2)
	h.pr("9", "another repo", "zoe", "fff6666", 20, func(e *model.Event) { e.Repo = "acme/web" })
	h.deploy("api", "prod", "aaa1111", 70)
	h.deploy("api", "staging", "bbb2222", 28)
	h.deploy("api", "staging", "ddd4444", 5)

	s := h.only()
	if got := numbers(s); !slices.Equal(got, []string{"#5", "#3"}) {
		t.Fatalf("changes %v, want #5 and #3, newest first", got)
	}
	if c := s.Changes[0]; c.Title != "fix: round tax" || c.Actor != "alice" || c.URL != "https://github.com/acme/api/pull/5" {
		t.Errorf("change = %+v", c)
	}
	if s.Service != "api" || s.Repo != "acme/api" || s.Current != "sha-aaa1111" || s.Next != "sha-ddd4444" || s.Back || !s.Complete || s.Total != 2 || s.OtherCommits != 0 {
		t.Errorf("service = %+v", s)
	}
	if want := "https://github.com/acme/api/compare/" + sha40("aaa1111") + "..." + sha40("ddd4444"); s.CompareURL != want {
		t.Errorf("compare = %s", s.CompareURL)
	}
	if s.Since == nil || !s.Since.Equal(pnow.Add(-5*time.Hour)) || len(s.Notes) != 0 {
		t.Errorf("since %v, notes %v", s.Since, s.Notes)
	}
}

func TestPendingSortsServices(t *testing.T) {
	h := newHistory(t)
	h.deploy("same", "staging", "aaa1111", 9)
	h.deploy("same", "prod", "aaa1111", 5)
	h.deploy("new", "staging", "bbb2222", 9)
	h.deploy("legacy", "prod", "ccc3333", 9)
	h.deploy("other", "dev", "ccc3333", 9)
	r := h.pending(store.AggScope{})
	if !slices.Equal(r.Same, []string{"same"}) || !slices.Equal(r.OnlyInTo, []string{"legacy"}) {
		t.Errorf("same %v, only in prod %v", r.Same, r.OnlyInTo)
	}
	if len(r.Services) != 1 || r.Services[0].Service != "new" || r.Services[0].Current != "" || len(r.Services[0].Notes) != 1 {
		t.Errorf("services %+v", r.Services)
	}
	if r := h.pending(store.AggScope{Services: []string{"same"}}); len(r.Services) != 0 || len(r.OnlyInTo) != 0 || len(r.Same) != 1 {
		t.Errorf("scoped to one service: %+v", r)
	}
}

func TestPendingFollowsManifestRevisions(t *testing.T) {
	// Flux reports no image, only the manifests commit it applied.
	noImage := func(rev string) func(*model.Event) {
		return func(e *model.Event) { e.Artifact, e.Ref = "", sha40(rev) }
	}
	bumpTo := func(sha string) func(*model.Event) {
		return func(e *model.Event) { e.Payload = strings.ReplaceAll(bump, "aaa1111", sha) }
	}
	h := newHistory(t)
	h.pr("2", "in prod", "alice", "aaa1111", 80)
	h.pr("3", "feat", "bob", "bbb2222", 30)
	h.pr("7", "bump prod", "bob", "1112222", 70, bumpTo("aaa1111"))
	h.pr("8", "bump staging", "bob", "3334444", 20, bumpTo("bbb2222"))
	h.deploy("api", "prod", "x", 69, noImage("1112222"))
	h.deploy("api", "staging", "y", 19, noImage("3334444"))
	s := h.only()
	if got := numbers(s); !slices.Equal(got, []string{"#3"}) || s.Current != "aaa1111" || s.Next != "bbb2222" {
		t.Errorf("changes %v from %s to %s", got, s.Current, s.Next)
	}

	h.pr("10", "bump prod again", "bob", "5556666", 3, bumpTo("bbb2222"))
	h.deploy("api", "prod", "z", 2, noImage("5556666"))
	if r := h.pending(store.AggScope{}); len(r.Services) != 0 || !slices.Equal(r.Same, []string{"api"}) {
		t.Errorf("one commit under two revisions: %+v", r)
	}
}

func TestPendingSaysWhenItIsntSure(t *testing.T) {
	t.Run("prod is older than the ledger", func(t *testing.T) {
		h := newHistory(t)
		h.pr("3", "feat", "bob", "bbb2222", 30)
		h.deploy("api", "prod", "aaa1111", 70)
		h.deploy("api", "staging", "bbb2222", 5)
		if s := h.only(); s.Complete || !slices.Equal(numbers(s), []string{"#3"}) || len(s.Notes) != 1 {
			t.Errorf("%+v", s)
		}
	})
	t.Run("staging goes back", func(t *testing.T) {
		h := newHistory(t)
		h.pr("2", "older", "alice", "aaa1111", 80)
		h.pr("3", "newer", "bob", "bbb2222", 30)
		h.deploy("api", "prod", "bbb2222", 20)
		h.deploy("api", "staging", "aaa1111", 5)
		s := h.only()
		if !s.Back || !slices.Equal(numbers(s), []string{"#3"}) {
			t.Errorf("%+v", s)
		}
		// Code hosts show nothing when the newer commit comes first.
		if want := sha40("aaa1111") + "..." + sha40("bbb2222"); !strings.HasSuffix(s.CompareURL, want) {
			t.Errorf("compare = %s, want …%s", s.CompareURL, want)
		}
	})
	t.Run("a repo with several services", func(t *testing.T) {
		h := newHistory(t)
		h.pr("2", "in prod", "alice", "aaa1111", 80)
		h.pr("3", "web only", "bob", "bbb2222", 30, service("web"))
		h.pr("4", "shared", "bob", "ccc3333", 28)
		h.pr("5", "api only", "bob", "ddd4444", 27, service("api"))
		h.pr("6", "a name nothing is deployed under", "bob", "eee5555", 26, service("acme-api"))
		h.deploy("api", "prod", "aaa1111", 70)
		h.deploy("api", "staging", "eee5555", 5)
		h.deploy("web", "prod", "bbb2222", 5)
		h.deploy("web", "staging", "bbb2222", 6)
		s := h.only()
		if !slices.Equal(numbers(s), []string{"#6", "#5", "#4"}) {
			t.Fatalf("changes %v", numbers(s))
		}
		if s.Changes[0].Unsure || s.Changes[1].Unsure || !s.Changes[2].Unsure {
			t.Errorf("only the shared one may not affect api: %+v", s.Changes)
		}
	})
	t.Run("a version that names no commit", func(t *testing.T) {
		h := newHistory(t)
		tag := func(v string) func(*model.Event) { return func(e *model.Event) { e.Artifact = "nginx:" + v } }
		h.deploy("proxy", "prod", "", 70, tag("1.27"))
		h.deploy("proxy", "staging", "", 5, tag("1.29"))
		if s := h.only(); s.Current != "1.27" || s.Next != "1.29" || len(s.Changes) != 0 || s.Complete || len(s.Notes) != 1 {
			t.Errorf("%+v", s)
		}
	})
	t.Run("built from a commit nobody merged", func(t *testing.T) {
		h := newHistory(t)
		h.pr("2", "in prod", "alice", "aaa1111", 80)
		h.pr("3", "feat", "bob", "bbb2222", 30)
		h.put("Build #9 success (hotfix)", 10, model.KindBuild, func(e *model.Event) { e.Ref = sha40("ccc3333") })
		h.deploy("api", "prod", "aaa1111", 70)
		h.deploy("api", "staging", "ccc3333", 5)
		if s := h.only(); len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "branch") {
			t.Errorf("%+v", s)
		}
	})
}

func TestPendingWithoutPullRequests(t *testing.T) {
	t.Run("direct pushes", func(t *testing.T) {
		h := newHistory(t)
		for sha, hours := range map[string]float64{"aaa1111": 80, "bbb2222": 30, "ccc3333": 20} {
			h.put("commit "+sha, hours, model.KindPush, func(e *model.Event) { e.Ref = sha40(sha) })
		}
		h.deploy("api", "prod", "aaa1111", 70)
		h.deploy("api", "staging", "ccc3333", 5)
		if got := numbers(h.only()); !slices.Equal(got, []string{"ccc3333", "bbb2222"}) {
			t.Errorf("changes %v", got)
		}
	})
	t.Run("pushes next to pull requests are counted", func(t *testing.T) {
		h := newHistory(t)
		h.pr("2", "in prod", "alice", "aaa1111", 80)
		h.put("part of #3", 31, model.KindPush, func(e *model.Event) { e.Ref = sha40("1231231") })
		h.pr("3", "feat", "bob", "bbb2222", 30)
		h.deploy("api", "prod", "aaa1111", 70)
		h.deploy("api", "staging", "bbb2222", 5)
		if s := h.only(); !slices.Equal(numbers(s), []string{"#3"}) || s.OtherCommits != 1 || s.Total != 1 {
			t.Errorf("%+v", s)
		}
	})
	t.Run("builds stand in", func(t *testing.T) {
		h := newHistory(t)
		for sha, hours := range map[string]float64{"aaa1111": 80, "bbb2222": 30, "ccc3333": 20} {
			h.put("built "+sha, hours, model.KindBuild, func(e *model.Event) { e.Ref = sha40(sha) })
		}
		h.deploy("api", "prod", "aaa1111", 70)
		h.deploy("api", "staging", "ccc3333", 5)
		if s := h.only(); !slices.Equal(numbers(s), []string{"ccc3333", "bbb2222"}) || !s.Complete {
			t.Errorf("%+v", s)
		}
	})
}

func TestPendingSignals(t *testing.T) {
	h := newHistory(t)
	h.pr("2", "in prod", "alice", "aaa1111", 80)
	h.pr("3", "feat", "bob", "bbb2222", 30)
	h.deploy("api", "prod", "aaa1111", 70)
	h.deploy("api", "staging", "aaa1111", 60)
	h.deploy("api", "staging", "bbb2222", 8)
	h.deploy("api", "staging", "bbb2222", 6) // reported again
	failed := func(e *model.Event) { e.Status = model.StatusFailed }
	h.deploy("api", "prod", "bbb2222", 4, failed)
	h.deploy("api", "prod", "bbb2222", 3, failed)
	alert := func(name, env, svc string, hours float64) {
		h.put(name, hours, model.KindAlert, func(e *model.Event) { e.Env, e.Service, e.Status = env, svc, model.StatusStarted })
	}
	alert("before it", "staging", "api", 9)
	alert("since", "staging", "api", 7)
	alert("in prod", "prod", "api", 7)
	alert("web", "staging", "web", 7)
	build := func(name string, hours float64, st model.Status) {
		h.put(name, hours, model.KindBuild, func(e *model.Event) { e.Ref, e.Status = sha40("bbb2222"), st })
	}
	build("Lint #1 failed (main)", 29, model.StatusFailed)
	build("Lint #2 success (main)", 28, model.StatusSucceeded)
	build("Tests #1 failed (main)", 29, model.StatusFailed)

	s := h.only()
	if s.Since == nil || !s.Since.Equal(pnow.Add(-8*time.Hour)) {
		t.Errorf("in staging since %v, want its first deploy", s.Since)
	}
	if len(s.Alerts) != 1 || s.Alerts[0].Title != "since" {
		t.Errorf("alerts %+v", s.Alerts)
	}
	if s.FailedDeploy == nil || !s.FailedDeploy.TS.Equal(pnow.Add(-3*time.Hour)) {
		t.Errorf("failed deploy %+v", s.FailedDeploy)
	}
	if len(s.FailedBuilds) != 1 || s.FailedBuilds[0].Title != "Tests #1 failed (main)" {
		t.Errorf("failed builds %+v", s.FailedBuilds)
	}
}

func TestPendingRemarksOnAlerts(t *testing.T) {
	ms := (12 * time.Minute).Milliseconds()
	r := &PendingReport{From: "staging", To: "prod"}
	got := r.Remarks(PendingService{Alerts: []model.Event{
		{Title: "Slow firing on api", Status: model.StatusStarted},
		{Title: "Slow resolved on api", Status: model.StatusSucceeded, DurationMS: &ms},
		{Title: "Slow resolved on api", Status: model.StatusSucceeded},
	}})
	want := []string{
		"Alert in staging since: Slow firing on api, still firing",
		"Alert in staging since: Slow resolved on api, lasted 12 min",
		"Alert in staging since: Slow resolved on api, over now",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestPendingMarkdown(t *testing.T) {
	h := newHistory(t)
	h.pr("2", "in prod", "alice", "aaa1111", 80)
	h.pr("3", "feat: *stars* for @everyone [x](http://evil)", "bob", "bbb2222", 30, files("main.go"))
	h.deploy("api", "prod", "aaa1111", 70)
	h.deploy("api", "staging", "bbb2222", 5)
	h.deploy("web", "prod", "ccc3333", 5)
	h.deploy("web", "staging", "ccc3333", 6)
	h.put("HighErrorRate firing", 4, model.KindAlert, func(e *model.Event) {
		e.Env, e.Service, e.Status = "staging", "api", model.StatusStarted
	})
	want := "### staging to prod: 1 change in 1 service\n\n" +
		"**api** `sha-aaa1111` → `sha-bbb2222`, in staging for 5 h ([compare](https://github.com/acme/api/compare/" + sha40("aaa1111") + "..." + sha40("bbb2222") + "))\n\n" +
		"- [#3](https://github.com/acme/api/pull/3) feat: \\*stars\\* for @\u200beveryone \\[x\\](http://evil) (bob)\n" +
		"- Alert in staging since: HighErrorRate firing, still firing\n\n" +
		"The same in both: web.\n"
	if got := h.pending(store.AggScope{}).Markdown(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Two versions say which commits lie between them, whenever those were made.
func TestPendingFollowsTheCommits(t *testing.T) {
	h := newHistory(t)
	h.push("first", "aaa0001", 100, after("aaa0000"))
	h.push("start of the branch", "bbb0001", 90, after("aaa0001"))
	h.pr("1", "list orders", "ana", "aaa0002", 80)
	h.push("list orders (#1)", "aaa0002", 80, after("aaa0001"))
	h.push("bump: version 0.4.0 → 0.5.0", "aaa0003", 79, after("aaa0002"))
	h.tag("v0.5.0", "aaa0003")
	h.push("bump: prepare 0.6.0-SNAPSHOT [skip ci]", "aaa0004", 78, after("aaa0003"))
	h.pr("7", "new menu", "bob", "ccc0001", 60)
	h.push("Merge pull request #7 from acme/menu", "ccc0001", 60, after("aaa0004", "bbb0001"))
	h.push("fix typo", "ccc0002", 55, after("ccc0001"))
	h.push("bump: version 0.5.0 → 0.6.0", "ccc0003", 50, after("ccc0002"))
	h.tag("v0.6.0", "ccc0003")
	h.push("hotfix", "ddd0001", 52, onBranch("hotfix"))
	h.deploy("api", "prod", "", 70, version("0.5.0"))
	h.deploy("api", "staging", "", 40, version("0.6.0"))

	s := h.only()
	if got := numbers(s); !slices.Equal(got, []string{"#7"}) || !s.Complete || s.Current != "0.5.0" || s.Next != "0.6.0" {
		t.Errorf("%s to %s: %q, complete %v", s.Current, s.Next, got, s.Complete)
	}
	if s.OtherCommits != 1 {
		t.Errorf("%d other commits, want only the typo", s.OtherCommits)
	}
	h.age()

	// The image of something else in the repo is no change of the service.
	h = newHistory(t)
	h.pr("1", "list orders", "ana", "aaa0001", 50)
	h.pr("2", "upgrade redis", "bob", "bbb0001", 45, func(e *model.Event) {
		e.Payload = `{"image_bumps":[{"file":"infrastructure/redis.yaml","old":"7.2","new":"7.4"}]}`
	})
	h.pr("3", "cache prices", "ana", "ccc0001", 40)
	h.deploy("api", "prod", "aaa0001", 30)
	h.deploy("api", "staging", "ccc0001", 20)
	if got := numbers(h.only()); !slices.Equal(got, []string{"#3"}) {
		t.Errorf("with another image: %q", got)
	}

	// Manifests don't come with an image.
	o := overlays{newHistory(t)}
	const flux = "infrastructure/flux/"
	o.pr("1", "list orders", "ana", "aaa0001", 50, touching("src/orders.go"))
	o.bump("bbb0001", "api", "prod", 45, flux+"prod/api.yaml=sha-0000000>sha-aaa0001")
	o.pr("2", "more memory in prod", "bob", "ccc0001", 40, touching(flux+"prod/api.yaml"))
	o.pr("3", "cache prices", "ana", "ddd0001", 30, touching("src/prices.go"))
	o.bump("eee0001", "api", "staging", 20, flux+"staging/api.yaml=sha-aaa0001>sha-ddd0001")
	o.apply("eee0001", 19, "staging", "prod")
	if got := numbers(o.only()); !slices.Equal(got, []string{"#3"}) {
		t.Errorf("with manifests in the same repo: %q", got)
	}

	// Where nothing is known but manifests, they are what changes.
	o = overlays{newHistory(t)}
	o.pr("1", "set up", "ana", "aaa0001", 50, touching(flux+"base/values.yaml"))
	o.bump("bbb0001", "web", "prod", 45, flux+"base/web.yaml=sha-0000000>sha-fff0001")
	o.pr("2", "more memory", "bob", "ccc0001", 40, touching(flux+"base/values.yaml"))
	o.apply("aaa0001", 49, "staging", "prod")
	o.apply("ccc0001", 39, "staging")
	if got := numbers(o.only()); !slices.Equal(got, []string{"#2"}) {
		t.Errorf("without an image: %q", got)
	}
}

// The Board shows who wrote a change, not only who promoted it.
func TestChangesetsCreditThePullRequest(t *testing.T) {
	h := newHistory(t)
	h.pr("3", "feat: rate limit", "bob", "bbb2222", 30)
	h.put("Build #7 success (main)", 29, model.KindBuild, func(e *model.Event) { e.Ref, e.Actor = sha40("bbb2222"), "ci-bot" })
	h.deploy("api", "prod", "bbb2222", 20, func(e *model.Event) { e.Actor = "alice" })
	h.pr("4", "docs: not built", "zoe", "ccc3333", 10)
	h.pr("5", "promote api to prod", "carol", "ddd4444", 21, func(e *model.Event) {
		e.Payload = strings.ReplaceAll(bump, "aaa1111", "bbb2222")
	})
	tags, err := normalize.NewTagResolver(nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Changesets(context.Background(), h.st, tags, pnow.Add(-48*time.Hour), pnow, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Changesets) != 2 {
		t.Fatalf("%d changes, want the two pull requests without the promotion: %+v", len(r.Changesets), r.Changesets)
	}
	if c := r.Changesets[slices.IndexFunc(r.Changesets, func(c Changeset) bool { return refsMatch(c.Sha, "bbb2222") })]; c.Title != "feat: rate limit" || c.Author != "bob" || !slices.Equal(c.Actors, []string{"alice", "bob", "carol", "ci-bot"}) {
		t.Errorf("title %q, author %q, actors %v", c.Title, c.Author, c.Actors)
	}
}

// Whoever promotes a change isn't its author, also when nothing says who is.
func TestAuthorOfAChange(t *testing.T) {
	promoted := func(e *model.Event) { e.Payload = bump }
	by := func(actor string) func(*model.Event) {
		return func(e *model.Event) { e.Ref, e.Actor = sha40("aaa1111"), actor }
	}
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 20, func(e *model.Event) { e.Actor = "alice" })
	h.pr("5", "promote api to prod", "carol", "ddd4444", 21, promoted)
	for _, step := range []struct {
		put  func()
		want string
	}{
		{func() {}, ""},
		{func() { h.put("Build #7 success (main)", 30, model.KindBuild, by("dave")) }, "dave"},
		{func() { h.put("feat: rate limit", 31, model.KindPush, by("erin")) }, "erin"},
		{func() { h.pr("3", "feat: rate limit", "bob", "aaa1111", 32) }, "bob"},
	} {
		step.put()
		if got := h.changes()["aaa1111"].Author; got != step.want {
			t.Errorf("author %q, want %q", got, step.want)
		}
	}
}

func TestLastStep(t *testing.T) {
	for _, tt := range []struct {
		envs, order []string
		from, to    string
	}{
		{envs: []string{"dev", "pr-1", "prod", "staging"}, from: "staging", to: "prod"},
		{envs: []string{"prod", "sandbox"}},
		{envs: []string{"dev", "prod-eu", "staging"}, from: "staging", to: "prod-eu"},
		{envs: []string{"lab", "live", "prod"}, order: []string{"lab", "live", "gone"}, from: "lab", to: "live"},
		{envs: []string{"blue", "green"}},
		{},
	} {
		if from, to := LastStep(tt.envs, tt.order); from != tt.from || to != tt.to {
			t.Errorf("%v: %q to %q, want %q to %q", tt.envs, from, to, tt.from, tt.to)
		}
	}
}
