package query

import (
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func (h history) remove(svc, env string, hours float64, muts ...func(*model.Event)) {
	h.deploy(svc, env, "0000000", hours, append([]func(*model.Event){func(e *model.Event) {
		e.Kind, e.Title, e.DedupKey = model.KindRemoval, "remove "+svc+" from "+env, "remove"+e.DedupKey
	}}, muts...)...)
}

func TestRemovedServiceRunsNowhere(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "staging", "aaaaaaa", 30)
	h.deploy("api", "prod", "aaaaaaa", 20)
	h.remove("api", "prod", 10)

	diff, err := Diff(t.Context(), h.st, "staging", "prod", time.Time{}, store.AggScope{})
	if err != nil || len(diff.Rows) != 1 || diff.Rows[0].OnlyIn != "staging" {
		t.Errorf("diff: %+v, %v", diff, err)
	}
	grid, err := VersionMatrix(t.Context(), h.st, []string{"staging", "prod"}, time.Time{}, store.AggScope{}, nil)
	if err != nil || len(grid.Services) != 1 || len(grid.Services[0].Cells) != 1 {
		t.Errorf("matrix: %+v, %v", grid, err)
	}
	if s := h.only(); s.Current != "" {
		t.Errorf("pending: %+v", s)
	}
	h.remove("api", "staging", 5)
	if r := h.pending(store.AggScope{}); len(r.Services) != 0 {
		t.Errorf("removed from both, but pending: %+v", r.Services)
	}
	if diff, err := Diff(t.Context(), h.st, "staging", "prod", time.Time{}, store.AggScope{}); err != nil || len(diff.Rows) != 0 {
		t.Errorf("removed from both, but in the diff: %+v, %v", diff, err)
	}
}

// Flux uninstalls a release whose first install failed.
func TestRemovalFixesNothing(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaaaaaa", 2, failed)
	h.remove("api", "prod", 1.9)
	var id string
	events, _, err := h.st.ListEvents(t.Context(), store.Filter{Kinds: []string{"deploy"}})
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	id = events[0].ID
	e, err := h.st.EventByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := AboutEvent(t.Context(), h.st, resolver(t), nil, *e); err != nil || r.Later != nil {
		t.Errorf("worked later: %+v, %v", r, err)
	}

	dora, err := DORA(t.Context(), h.st, resolver(t), pnow.Add(-24*time.Hour), pnow, 0, store.AggScope{}, nil)
	if err != nil || dora.Overall.Deploys != 1 {
		t.Errorf("deployments: %+v, %v", dora, err)
	}
}

func TestRemovalAsCause(t *testing.T) {
	st, alert := ledger(t,
		deployed("deploy", 3*time.Hour, "v1"),
		deployed("removal", 10*time.Minute, "v1").with(func(c *change) { c.kind = model.KindRemoval }))
	c, err := AlertCause(t.Context(), st, defaultTags(t), alert)
	if err != nil || c == nil || c.Event == nil || c.Event.Title != "removal" {
		t.Errorf("%+v, %v", c, err)
	}
}

func TestRemovedServiceIsNotOverdue(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaaaaaa", 100)
	h.promote("api", "prod", "fff1111", "ddd1111", 10)
	expect(t, h.overdue(), "not_deployed api")
	h.remove("api", "prod", 9, failed)
	expect(t, h.overdue(), "not_deployed api")
	h.remove("api", "prod", 8)
	expect(t, h.overdue())

	// Something else of the service was removed.
	object := func(name string) func(*model.Event) {
		return func(e *model.Event) { e.Facts = `{"facts":{"object_kind":"HelmRelease","object_name":"` + name + `"}}` }
	}
	h = newHistory(t)
	h.deploy("api", "prod", "aaaaaaa", 100, object("api"))
	h.deploy("api", "prod", "aaaaaaa", 99, object("api-cache"))
	h.promote("api", "prod", "fff1111", "ddd1111", 10)
	h.remove("api", "prod", 8, object("api-cache"))
	expect(t, h.overdue(), "not_deployed api")

	// Removed first, and then it should have come back.
	h = newHistory(t)
	h.deploy("api", "prod", "aaaaaaa", 100)
	h.remove("api", "prod", 11)
	h.promote("api", "prod", "fff1111", "ddd1111", 10)
	expect(t, h.overdue(), "not_deployed api")
}

func TestHandoffCountsRemovals(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaaaaaa", 3)
	h.remove("api", "prod", 2)
	r, err := Handoff(t.Context(), h.st, pnow.Add(-24*time.Hour), nil)
	if err != nil || r.Removals != 1 || r.DeploysByEnv["prod"].Total != 1 {
		t.Errorf("%+v, %v", r, err)
	}
	if md, slack := r.Markdown(), r.SlackText(); !strings.Contains(md, "- removals: 1\n") || !strings.Contains(slack, "removals 1") {
		t.Errorf("%s\n%s", md, slack)
	}
}
