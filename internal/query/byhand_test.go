package query

import (
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// byHand is a change with a tool that names neither the cluster nor the object that Flux
// or Argo CD deploys there.
func byHand(e *model.Event) {
	e.Source, e.Cluster, e.Title = model.SourceKubectl, "", "kubectl set image deploy/api"
	e.Namespace = "shop"
	e.DedupKey = "by hand " + e.DedupKey
}

// Flux's own objects are mostly in another namespace than what they deploy.
func byFlux(e *model.Event) {
	e.Cluster, e.Title = "prod-eu", "Kustomization flux-system/api: Deployment api configured"
	e.Namespace, e.Facts = "flux-system", `{"facts":{"object_kind":"Kustomization","object_name":"api"}}`
}

func undone(e *model.Event) { byHand(e); e.Kind = model.KindRollback }

// Flux deployed b, and somebody went back to a by hand.
func hotfixed(t *testing.T) history {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 30, byFlux)
	h.deploy("api", "prod", "bbb2222", 10, byFlux)
	h.deploy("api", "prod", "aaa1111", 5, undone)
	return h
}

func TestWhereKnowsWhatWasDoneByHand(t *testing.T) {
	prod := func(h history, sha string) WhereEnv {
		t.Helper()
		r, err := Where(t.Context(), h.st, resolver(t), sha, nil)
		if err != nil || len(r.Envs) != 1 {
			t.Fatalf("%s: %+v, %v", sha, r, err)
		}
		return r.Envs[0]
	}
	h := hotfixed(t)
	if e := prod(h, "bbb2222"); e.RolledBack == nil || e.RolledBack.Source != model.SourceKubectl {
		t.Errorf("what was rolled back: %+v", e)
	}
	if e := prod(h, "aaa1111"); e.RolledBack != nil || e.Applied.Source != model.SourceKubectl {
		t.Errorf("what it went back to: %+v", e)
	}
	h.deploy("api", "prod", "bbb2222", 4, byFlux) // which doesn't care
	if e := prod(h, "bbb2222"); e.RolledBack != nil {
		t.Errorf("Flux put it back: %+v", e)
	}

	// With the name of another cluster, it can't have been there.
	h = newHistory(t)
	h.deploy("api", "prod", "aaa1111", 30, byFlux)
	h.deploy("api", "prod", "bbb2222", 10, byFlux)
	h.deploy("api", "prod", "aaa1111", 5, undone, onCluster("prod-us"))
	if e := prod(h, "bbb2222"); e.RolledBack != nil {
		t.Errorf("rolled back elsewhere: %+v", e)
	}
}

func TestChangesetsKnowWhatWasDoneByHand(t *testing.T) {
	stage := func(h history, sha string) ChangeStage {
		t.Helper()
		r, err := Changesets(t.Context(), h.st, resolver(t), pnow.Add(-48*time.Hour), pnow, store.AggScope{})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(r.Changesets, func(c Changeset) bool { return c.Sha == sha })
		if i < 0 || len(r.Changesets[i].Stages) != 1 {
			t.Fatalf("%s: %+v", sha, r.Changesets)
		}
		return r.Changesets[i].Stages[0]
	}
	h := hotfixed(t)
	if s := stage(h, "bbb2222"); s.RolledBack == nil || !s.RolledBack.Equal(pnow.Add(-5*time.Hour)) {
		t.Errorf("what was rolled back: %+v", s)
	}
	if s := stage(h, "aaa1111"); s.RolledBack != nil || s.Arrived == nil || !s.Arrived.Equal(pnow.Add(-30*time.Hour)) {
		t.Errorf("what it went back to: %+v", s)
	}
	h.deploy("api", "prod", "bbb2222", 4, byFlux)
	if s := stage(h, "bbb2222"); s.RolledBack != nil {
		t.Errorf("Flux put it back: %+v", s)
	}

	gone := func(what string, tell func(h history)) {
		t.Helper()
		h := newHistory(t)
		tell(h)
		if s := stage(h, "bbb2222"); s.RolledBack == nil || !s.RolledBack.Equal(pnow.Add(-5*time.Hour)) {
			t.Errorf("%s: %+v", what, s)
		}
	}
	noCluster := func(e *model.Event) { e.Cluster = "" }
	gone("deployed by hand, and Flux put its version back", func(h history) {
		h.deploy("api", "prod", "aaa1111", 30, byFlux)
		h.deploy("api", "prod", "bbb2222", 10, byHand)
		h.deploy("api", "prod", "aaa1111", 5, byFlux)
	})
	gone("back to what was deployed by hand", func(h history) {
		h.deploy("api", "prod", "aaa1111", 30, byHand)
		h.deploy("api", "prod", "bbb2222", 10, byFlux)
		h.deploy("api", "prod", "aaa1111", 5, byFlux)
	})
	gone("back to a version from too long ago", func(h history) {
		h.deploy("api", "prod", "bbb2222", 10, byFlux)
		h.deploy("api", "prod", "aaa1111", 5, undone)
	})
	gone("on a cluster that was named", func(h history) {
		h.deploy("api", "prod", "aaa1111", 30, byFlux)
		h.deploy("api", "prod", "bbb2222", 10, byFlux)
		h.deploy("api", "prod", "aaa1111", 5, undone, onCluster("prod-eu"))
	})
	gone("from before the Alert named the cluster", func(h history) {
		h.deploy("api", "prod", "aaa1111", 30, byFlux, noCluster)
		h.deploy("api", "prod", "bbb2222", 10, byFlux)
		h.deploy("api", "prod", "aaa1111", 5, byFlux)
	})

	// Only one of the clusters is known to have gone back.
	h = newHistory(t)
	h.deploy("api", "prod", "aaa1111", 30, byFlux)
	h.deploy("api", "prod", "bbb2222", 10, byFlux)
	h.deploy("api", "prod", "bbb2222", 9, byFlux, onCluster("prod-us"))
	h.deploy("api", "prod", "aaa1111", 5, undone, onCluster("prod-us"))
	if s := stage(h, "bbb2222"); s.RolledBack != nil {
		t.Errorf("still in the other cluster: %+v", s)
	}
}

func TestShowKnowsWhatWasDoneByHand(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 30, byFlux)
	h.deploy("api", "prod", "bbb2222", 10, byFlux, failed)
	h.deploy("api", "prod", "ccc3333", 9, byHand)
	h.deploy("api", "prod", "ddd4444", 8, byFlux)
	h.deploy("api", "prod", "eee5555", 7, undone, onCluster("prod-us"))
	about := func(sha string) *EventReport {
		t.Helper()
		events, _, err := h.st.ListEvents(t.Context(), store.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(events, func(e model.Event) bool { return e.Artifact == "ghcr.io/acme/api:sha-"+sha })
		r, err := AboutEvent(t.Context(), h.st, resolver(t), nil, events[i])
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := about("bbb2222"); r.Later == nil || r.Later.Source != model.SourceKubectl {
		t.Errorf("repaired by %+v", r.Later)
	}
	if r := about("ddd4444"); r.Previous == nil || r.Previous.Source != model.SourceKubectl {
		t.Errorf("before it ran %+v", r.Previous)
	}
}

func TestHandoffKnowsWhatWasDoneByHand(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "bbb2222", 30, byFlux, failed, func(e *model.Event) {
		e.Payload = `{"attempts":3,"last_attempt":"` + model.FormatTS(pnow.Add(-6*time.Hour)) + `"}`
	})
	failing := func() int {
		t.Helper()
		r, err := Handoff(t.Context(), h.st, pnow.Add(-8*time.Hour), nil)
		if err != nil {
			t.Fatal(err)
		}
		return len(r.StillFailing)
	}
	if n := failing(); n != 1 {
		t.Fatalf("%d are still failing, want 1", n)
	}
	h.deploy("api", "prod", "aaa1111", 5, byHand)
	if n := failing(); n != 0 {
		t.Errorf("%d are still failing after somebody repaired it", n)
	}
}

func TestQuietVersionDeployedByHand(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 30, byFlux)
	h.deploy("api", "prod", "bbb2222", 20, byHand)
	h.deploy("api", "prod", "ccc3333", 1, byFlux)
	events, _, err := h.st.ListEvents(t.Context(), store.Filter{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	quiet, err := lastQuiet(t.Context(), h.st, events[0], pnow.Add(-2*time.Hour))
	if err != nil || quiet == nil || quiet.Event.Source != model.SourceKubectl {
		t.Errorf("%+v, %v", quiet, err)
	}
}
