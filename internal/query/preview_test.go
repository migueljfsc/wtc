package query

import (
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

func release(name string) string {
	return normalize.EncodeFactsRecord(normalize.Facts{Source: "flux", ObjectKind: "HelmRelease", ObjectName: name}, nil)
}

// asFlux makes it a HelmRelease that names the commit of its application.
func asFlux(commit string) func(*model.Event) {
	return func(e *model.Event) {
		e.Source, e.Ref, e.Artifact = model.SourceFlux, commit, "shop@6.9.0"
		e.Title, e.Facts = "HelmRelease apps/"+e.Service+": UpgradeSucceeded", release(e.Service)
		e.Payload = `{"commit":"` + commit + `","revision":"6.9.0"}`
	}
}

func TestWhereAboutAPreview(t *testing.T) {
	const commit = "3333333ccccccc3333333ccccccc3333333ccccc"
	h := newHistory(t)
	h.deploy("shop", "pr-12", commit, 5, asFlux(commit))
	where := func() WhereEnv {
		t.Helper()
		r, err := Where(t.Context(), h.st, resolver(t), commit[:7], model.DefaultPreviews)
		if err != nil || len(r.Envs) != 1 {
			t.Fatalf("%+v, %v", r, err)
		}
		return r.Envs[0]
	}
	// It says which commit it runs, and nothing had to be merged for it.
	e := where()
	if len(e.Unknown) != 0 {
		t.Errorf("unknown: %q", e.Unknown)
	}
	if e.Removed != nil {
		t.Errorf("removed: %+v", e.Removed)
	}

	// What brought the commit elsewhere later didn't bring it to the preview.
	h.promote("shop", "staging", "9999999", commit[:7], 4.5)
	if e := where(); e.Intent != nil || e.LagMS != nil || len(e.Unknown) != 0 {
		t.Errorf("%+v", e)
	}

	// Another object of the service, and then the preview itself.
	h.remove("shop", "pr-12", 4, func(e *model.Event) { e.DedupKey, e.Facts = "cache", release("cache") })
	if e := where(); e.Removed != nil {
		t.Errorf("removed: %+v", e.Removed)
	}
	h.remove("shop", "pr-12", 3, func(e *model.Event) { e.Facts = release("shop") })
	if e := where(); e.Removed == nil || !e.Removed.TS.Equal(pnow.Add(-3*time.Hour)) {
		t.Errorf("%+v", e.Removed)
	}
}

// Gone from one cluster, but not from the other.
func TestWhereRemovedFromOneCluster(t *testing.T) {
	h := newHistory(t)
	in := func(cluster string) func(*model.Event) {
		return func(e *model.Event) { e.Cluster, e.DedupKey = cluster, cluster+e.DedupKey }
	}
	h.deploy("shop", "prod", "aaaaaaa", 5, in("eu"))
	h.deploy("shop", "prod", "aaaaaaa", 4, in("us"))
	removed := func() *model.Event {
		t.Helper()
		r, err := Where(t.Context(), h.st, resolver(t), "aaaaaaa", model.DefaultPreviews)
		if err != nil || len(r.Envs) != 1 {
			t.Fatalf("%+v, %v", r, err)
		}
		return r.Envs[0].Removed
	}
	h.remove("shop", "prod", 3, in("us"))
	if e := removed(); e != nil {
		t.Errorf("eu still has it: %+v", e)
	}
	h.remove("shop", "prod", 2, in("eu"))
	if e := removed(); e == nil || e.Cluster != "eu" {
		t.Errorf("%+v", e)
	}
}

// With its commit, a release says more than which chart it has.
func TestDiffByTheApplicationsCommit(t *testing.T) {
	for other, same := range map[string]bool{"aaaaaaa": true, "bbbbbbb": false} {
		h := newHistory(t)
		h.deploy("shop", "staging", "aaaaaaa", 5, asFlux("aaaaaaa"))
		h.deploy("shop", "prod", other, 4, asFlux(other))
		r, err := Diff(t.Context(), h.st, h.resolver(), "staging", "prod", time.Time{}, store.AggScope{})
		if err != nil || len(r.Rows) != 1 {
			t.Fatalf("%+v, %v", r, err)
		}
		if row := r.Rows[0]; row.InSync != same || row.A != "aaaaaaa" || row.B != other || row.Basis != BasisImage {
			t.Errorf("%s: %+v", other, row)
		}
	}
}

// The portal compares environments by the tag.
func TestMatrixNamesTheApplicationsCommit(t *testing.T) {
	h := newHistory(t)
	h.deploy("shop", "staging", "aaaaaaa", 5, asFlux(sha40("aaaaaaa")))
	h.deploy("shop", "staging", "bbbbbbb", 4, asFlux(sha40("bbbbbbb")), func(e *model.Event) { e.Cluster = "eu" })
	h.deploy("shop", "staging", "aaaaaaa", 3, asFlux(sha40("aaaaaaa")), func(e *model.Event) { e.Cluster = "us" })
	m, err := VersionMatrix(t.Context(), h.st, h.resolver(), []string{"staging"}, time.Time{}, store.AggScope{}, nil)
	if err != nil || len(m.Services) != 1 {
		t.Fatalf("%+v, %v", m, err)
	}
	c := m.Services[0].Cells["staging"]
	if c.Tag != "aaaaaaa" || c.Artifact != "shop@6.9.0" || len(c.Clusters) != 2 || c.Clusters[0].Version == c.Clusters[1].Version {
		t.Errorf("%+v", c)
	}
}

// Reports that look at many events know the application's commit as well.
func TestReportsByTheApplicationsCommit(t *testing.T) {
	const day = 24
	h := newHistory(t)
	// The manifests are in the same repo, where an old pull request set another tag.
	h.pr("1", "bump api", "bob", "0001111", 29*day, func(e *model.Event) {
		e.Service, e.Env, e.Payload = "api", "prod", `{"image_bumps":[{"old":"sha-9999998","new":"sha-9999999"}]}`
	})
	for i := range 6 {
		sha, at := sha40(sha7("aaa", i)), float64(28*day-2*day*i)
		h.pr(string(rune('2'+i)), "change", "alice", sha, at)
		h.deploy("api", "staging", sha, at-1, asFlux(sha))
		h.deploy("api", "prod", sha, at-12, asFlux(sha))
	}
	h.deploy("api", "prod", sha40(sha7("aaa", 0)), 27*day, asFlux(sha40(sha7("aaa", 0)))) // other values
	h.pr("8", "feat: rate limit", "bob", "bbb2222", 6*day+1)
	h.deploy("api", "staging", "bbb2222", 6*day, asFlux(sha40("bbb2222")))

	if s := h.only(); !slices.Equal(numbers(s), []string{"#8"}) {
		t.Errorf("pending: %+v", s)
	}
	items := h.overdue()
	expect(t, items, "waiting api")
	if len(items) == 1 && items[0].What != "bbb2222 in staging, not in prod" {
		t.Errorf("overdue: %+v", items[0])
	}
	r, err := DORA(t.Context(), h.st, resolver(t), DORAInput{Since: pnow.AddDate(0, 0, -30), Until: pnow, Scope: store.AggScope{Envs: []string{"prod"}}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Overall.Deploys != 6 {
		t.Errorf("dora: %+v", r.Overall)
	}
}
