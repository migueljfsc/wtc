package query

import (
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func rollback(e *model.Event) {
	e.Source, e.Kind, e.DedupKey = model.SourceHelm, model.KindRollback, "rollback"+e.DedupKey
}

func inFull(e *model.Event) { e.Ref = sha40(e.Artifact[len(e.Artifact)-7:]) }

// rolledBack has staging and prod on b, and then prod back on a.
func rolledBack(t *testing.T) history {
	h := newHistory(t)
	h.deploy("api", "staging", "aaa1111", 40)
	h.deploy("api", "prod", "aaa1111", 30)
	h.deploy("api", "staging", "bbb2222", 20)
	h.deploy("api", "prod", "bbb2222", 10)
	h.deploy("api", "prod", "aaa1111", 5, rollback)
	return h
}

func TestRollbackIsWhatRuns(t *testing.T) {
	h := rolledBack(t)
	const a, b = "ghcr.io/acme/api:sha-aaa1111", "ghcr.io/acme/api:sha-bbb2222"

	diff, err := Diff(t.Context(), h.st, "staging", "prod", time.Time{}, store.AggScope{})
	if err != nil || len(diff.Rows) != 1 || diff.Rows[0].InSync || diff.Rows[0].A != "sha-bbb2222" || diff.Rows[0].B != "sha-aaa1111" {
		t.Errorf("diff: %+v, %v", diff, err)
	}
	if diff, err = Diff(t.Context(), h.st, "staging", "prod", pnow.Add(-6*time.Hour), store.AggScope{}); err != nil || !diff.Rows[0].InSync {
		t.Errorf("diff before it: %+v, %v", diff, err)
	}
	grid, err := VersionMatrix(t.Context(), h.st, []string{"staging", "prod"}, time.Time{}, store.AggScope{}, nil)
	if err != nil || len(grid.Services) != 1 || grid.Services[0].Cells["prod"].Artifact != a {
		t.Errorf("matrix: %+v, %v", grid, err)
	}
	if s := h.only(); s.Current != "sha-aaa1111" || s.Next != "sha-bbb2222" {
		t.Errorf("pending: %+v", s)
	}
}

func TestFailedRollbackChangesNothing(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 30)
	h.deploy("api", "prod", "bbb2222", 10)
	h.deploy("api", "prod", "aaa1111", 5, rollback, failed)
	h.deploy("api", "staging", "bbb2222", 20)
	diff, err := Diff(t.Context(), h.st, "staging", "prod", time.Time{}, store.AggScope{})
	if err != nil || len(diff.Rows) != 1 || !diff.Rows[0].InSync {
		t.Errorf("diff: %+v, %v", diff, err)
	}
	r, err := Handoff(t.Context(), h.st, pnow.Add(-7*time.Hour), nil)
	if err != nil || r.Rollbacks != 1 || len(r.Failures) != 1 {
		t.Errorf("handoff: %+v, %v", r, err)
	}
}

func TestWhereKnowsRollbacks(t *testing.T) {
	prod := func(h history, sha string) WhereEnv {
		t.Helper()
		r, err := Where(t.Context(), h.st, resolver(t), sha, nil)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(r.Envs, func(e WhereEnv) bool { return e.Env == "prod" })
		if i < 0 {
			t.Fatalf("%s isn't in prod: %+v", sha, r)
		}
		return r.Envs[i]
	}

	h := rolledBack(t)
	if e := prod(h, "aaa1111"); e.Applied.Kind != model.KindDeploy || e.Again == nil || e.Again.Kind != model.KindRollback || e.RolledBack != nil {
		t.Errorf("what it went back to: %+v", e)
	}
	if e := prod(h, "bbb2222"); e.RolledBack == nil || e.RolledBack.Kind != model.KindRollback {
		t.Errorf("what was rolled back: %+v", e)
	}

	// When it was there before is too long ago for the ledger.
	old := newHistory(t)
	old.deploy("api", "prod", "bbb2222", 10)
	old.deploy("api", "prod", "aaa1111", 5, rollback)
	if e := prod(old, "bbb2222"); e.RolledBack == nil {
		t.Errorf("rolled back to an unknown deploy: %+v", e)
	}

	// The next version has the change again, as far as anyone knows.
	h.deploy("api", "prod", "ccc3333", 3)
	if e := prod(h, "bbb2222"); e.RolledBack != nil {
		t.Errorf("deployed since: %+v", e)
	}
	// This one goes back to what came after it.
	h.deploy("api", "prod", "ddd4444", 2)
	h.deploy("api", "prod", "ccc3333", 1, rollback)
	if e := prod(h, "bbb2222"); e.RolledBack != nil {
		t.Errorf("rolled back to a later version: %+v", e)
	}
	if e := prod(h, "ddd4444"); e.RolledBack == nil {
		t.Errorf("the last version: %+v", e)
	}
}

// A merged revert is a deploy like any other, of the version from before.
func TestWhereKnowsReverts(t *testing.T) {
	o := overlays{newHistory(t)}
	o.bump("e0e0e01", "api", "prod", 9, prodFile+"=sha-aaa1111>sha-bbb2222")
	o.deploy("api", "prod", "", 8.9, manifests("e0e0e01"))
	o.bump("e0e0e02", "api", "prod", 5, prodFile+"=sha-bbb2222>sha-ccc3333")
	o.deploy("api", "prod", "", 4.9, manifests("e0e0e02"))
	at := func(sha string) *model.Event {
		t.Helper()
		r, err := Where(t.Context(), o.st, resolver(t), sha, nil)
		if err != nil || len(r.Envs) != 1 {
			t.Fatalf("%+v, %v", r, err)
		}
		return r.Envs[0].RolledBack
	}
	if e := at("ccc3333"); e != nil {
		t.Errorf("runs, but was rolled back by %+v", e)
	}
	o.bump("e0e0e03", "api", "prod", 3, prodFile+"=sha-ccc3333>sha-bbb2222")
	o.deploy("api", "prod", "", 2.9, manifests("e0e0e03"))
	if e := at("ccc3333"); e == nil || e.Ref != sha40("e0e0e03") {
		t.Errorf("reverted by %+v", e)
	}
	if e := at("bbb2222"); e != nil {
		t.Errorf("runs again, but was rolled back by %+v", e)
	}
}

func TestChangesetsKnowRollbacks(t *testing.T) {
	const day = 24
	// where says for each env that a change got to whether it is still there.
	where := func(h history, sha string, since float64) map[string]string {
		t.Helper()
		r, err := Changesets(t.Context(), h.st, resolver(t), pnow.Add(-time.Duration(since*float64(time.Hour))), pnow, store.AggScope{Envs: []string{"prod"}})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, c := range r.Changesets {
			if c.Sha != sha {
				continue
			}
			for _, s := range c.Stages {
				out[s.Env] = string(s.Status)
				if s.RolledBack != nil {
					out[s.Env] = "gone since " + pnow.Sub(*s.RolledBack).String()
				}
				if there := slices.Contains(c.Envs, s.Env); there != (out[s.Env] == "succeeded") {
					t.Errorf("%s in %s: %s, but envs are %q", sha, s.Env, out[s.Env], c.Envs)
				}
			}
		}
		return out
	}
	expect := func(what string, got map[string]string, staging, prod string) {
		t.Helper()
		if got["staging"] != staging || got["prod"] != prod {
			t.Errorf("%s: %v, want %q in staging and %q in prod", what, got, staging, prod)
		}
	}
	const there = "succeeded"

	h := rolledBack(t)
	expect("what it went back to", where(h, "aaa1111", 2*day), there, there)
	expect("what was rolled back", where(h, "bbb2222", 2*day), there, "gone since 5h0m0s")
	expect("the version before is too long ago", where(h, "bbb2222", 21), there, "gone since 5h0m0s")
	h.deploy("api", "prod", "aaa1111", 4) // with other values
	expect("deployed again", where(h, "bbb2222", 2*day), there, "gone since 5h0m0s")

	h.deploy("api", "prod", "bbb2222", 3, failed)
	expect("tried again", where(h, "bbb2222", 2*day), there, "failed")
	h.deploy("api", "prod", "ccc3333", 2)
	expect("replaced by the next", where(h, "aaa1111", 2*day), there, there)

	h = rolledBack(t)
	h.deploy("api", "prod", "ccc3333", 3)
	h.deploy("api", "prod", "ddd4444", 2)
	h.deploy("api", "prod", "ccc3333", 1, rollback)
	expect("back to a later one", where(h, "bbb2222", 2*day), there, there)

	h = newHistory(t)
	h.deploy("api", "prod", "aaa1111", 9, onCluster("eu"))
	h.deploy("api", "prod", "bbb2222", 8, onCluster("eu"))
	h.deploy("api", "prod", "bbb2222", 7, onCluster("us"))
	h.deploy("api", "prod", "aaa1111", 6, rollback, onCluster("eu"))
	expect("still on another cluster", where(h, "bbb2222", 2*day), "", there)

	// Which of two in the same second came last can't be told, but it must stay the same.
	h = newHistory(t)
	h.deploy("api", "prod", "aaa1111", 9)
	h.deploy("api", "prod", "ccc3333", 8)
	h.deploy("api", "prod", "aaa1111", 7)
	h.deploy("api", "prod", "bbb2222", 7)
	for range 20 { // maps have no order
		expect("before two at once", where(h, "ccc3333", 2*day), "", "gone since 7h0m0s")
	}

	h = newHistory(t)
	object := func(name string) func(*model.Event) {
		return func(e *model.Event) { e.Title = "HelmRelease shop/" + name + ": UpgradeSucceeded" }
	}
	h.deploy("shop", "prod", "aaa1111", 9, object("shop"))
	h.deploy("shop", "prod", "bbb2222", 8, object("shop-jobs"))
	h.deploy("shop", "prod", "aaa1111", 7, object("shop"))
	expect("another object of the service", where(h, "bbb2222", 2*day), "", there)
}

// Going back to a change isn't its arrival, or it would seem to have taken that long.
func TestArrivalOfAChange(t *testing.T) {
	h := rolledBack(t)
	for since, want := range map[float64]string{48: "30h0m0s", 21: "unknown"} {
		r, err := Changesets(t.Context(), h.st, resolver(t), pnow.Add(-time.Duration(since*float64(time.Hour))), pnow, store.AggScope{})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(r.Changesets, func(c Changeset) bool { return c.Sha == "aaa1111" })
		stages := r.Changesets[i].Stages
		prod := stages[slices.IndexFunc(stages, func(s ChangeStage) bool { return s.Env == "prod" })]
		got := "unknown"
		if prod.Arrived != nil {
			got = pnow.Sub(*prod.Arrived).String()
		}
		if got != want || !prod.TS.Equal(pnow.Add(-5*time.Hour)) {
			t.Errorf("looking back %vh: arrived %s ago, latest deploy at %s; want %s", since, got, prod.TS, want)
		}
	}
}

func TestDORABlamesWhatWasRolledBack(t *testing.T) {
	const window = time.Hour
	measure := func(h history) DORAMetrics {
		t.Helper()
		r, err := DORA(t.Context(), h.st, resolver(t), pnow.Add(-24*time.Hour), pnow, window, store.AggScope{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r.Overall
	}
	h := newHistory(t)
	h.deploy("web", "prod", "ccc3333", 5.1)
	h.deploy("api", "prod", "aaa1111", 5.8)
	h.deploy("api", "prod", "bbb2222", 5.2)
	h.deploy("api", "prod", "aaa1111", 5, rollback)
	if m := measure(h); m.Deploys != 3 || m.Failures != 1 {
		t.Errorf("%d deploys, %d failures; want 3 and 1", m.Deploys, m.Failures)
	}

	h = newHistory(t)
	h.deploy("api", "prod", "bbb2222", 7)
	h.deploy("api", "prod", "aaa1111", 5, rollback)
	if m := measure(h); m.Deploys != 1 || m.Failures != 0 {
		t.Errorf("long after: %d deploys, %d failures; want 1 and 0", m.Deploys, m.Failures)
	}

	h = newHistory(t)
	h.deploy("web", "prod", "ccc3333", 5.1)
	h.deploy("api", "prod", "bbb2222", 5.2)
	h.deploy("api", "prod", "aaa1111", 5, rollback, func(e *model.Event) { e.Service = "" })
	if m := measure(h); m.Failures != 1 {
		t.Errorf("a rollback of who knows what: %d failures, want 1", m.Failures)
	}

	// Flux undoes an upgrade that fails: the version before it did nothing wrong.
	h = newHistory(t)
	h.deploy("api", "prod", "aaa1111", 5.3)
	h.deploy("api", "prod", "bbb2222", 5.2, failed)
	h.deploy("api", "prod", "aaa1111", 5.1, rollback)
	if m := measure(h); m.Deploys != 2 || m.Failures != 1 {
		t.Errorf("a failed upgrade: %d deploys, %d failures; want 2 and 1", m.Deploys, m.Failures)
	}

	h = newHistory(t)
	h.deploy("api", "prod", "bbb2222", 5.2)
	h.pr("12", `Revert "faster checkout"`, "bob", "e0e0e01", 5, func(e *model.Event) { e.Service, e.Env = "api", "prod" })
	if m := measure(h); m.Failures != 1 {
		t.Errorf("a merged revert: %d failures, want 1", m.Failures)
	}
}

// Going back is no delivery of the old version.
func TestLeadTimeLeavesOutRollbacks(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "faster checkout", "ana", "aaa1111", 9)
	h.deploy("api", "prod", "aaa1111", 2, rollback)
	r, err := DORA(t.Context(), h.st, resolver(t), pnow.Add(-24*time.Hour), pnow, 0, store.AggScope{}, nil)
	if err != nil || len(r.LeadTime) != 0 {
		t.Errorf("%+v, %v", r.LeadTime, err)
	}
}

func TestOverdueKnowsRollbacks(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 90)
	h.deploy("api", "prod", "bbb2222", 80)
	h.promote("api", "prod", "e0e0e01", "ccc3333", 30)
	h.deploy("api", "prod", "aaa1111", 29, rollback)
	expect(t, h.overdue(), "not_deployed api") // the rollback isn't what was merged
	h.deploy("api", "prod", "aaa1111", 28, func(e *model.Event) { e.Source = model.SourceArgoCD })
	expect(t, h.overdue(), "not_deployed api") // and neither is what ran since

	h.deploy("api", "prod", "ccc3333", 27)
	h.deploy("api", "prod", "bbb2222", 25, rollback, func(e *model.Event) { e.Status = model.StatusStarted })
	expect(t, h.overdue(), "not_finished api")
}

func TestPendingCountsFromRollback(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "ccc3333", 50)
	h.deploy("api", "staging", "aaa1111", 40, inFull)
	h.deploy("api", "staging", "bbb2222", 30, inFull)
	h.deploy("api", "staging", "aaa1111", 20, rollback, inFull)
	if s := h.only(); s.Next != "sha-aaa1111" || s.Since == nil || !s.Since.Equal(pnow.Add(-20*time.Hour)) {
		t.Errorf("%+v, since %v", s, s.Since)
	}
}
