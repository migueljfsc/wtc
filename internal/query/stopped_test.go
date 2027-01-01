package query

import (
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// runs lets a Kustomization report at its interval, from and until some hours ago.
func (h history) runs(cluster, object string, every time.Duration, from, until float64) {
	h.t.Helper()
	hours := func(n float64) time.Time { return pnow.Add(-time.Duration(n * float64(time.Hour))) }
	for at := hours(from); !at.After(hours(until)); at = at.Add(every) {
		if _, err := h.st.NoteReconciler(h.t.Context(), cluster, object, every, at); err != nil {
			h.t.Fatal(err)
		}
	}
}

// flux is a deploy by a Kustomization that is named like the service.
func (h history) flux(svc, env, sha string, hours float64, muts ...func(*model.Event)) {
	h.deploy(svc, env, sha, hours, append([]func(*model.Event){func(e *model.Event) {
		e.Source, e.Cluster, e.DedupKey = model.SourceFlux, env, "flux:"+env+":Kustomization/shop/"+svc+":"+sha+":"
	}}, muts...)...)
}

func TestOverdueStoppedReconciling(t *testing.T) {
	const every = 10 * time.Minute
	setup := func(t *testing.T, silent float64) history {
		h := newHistory(t)
		h.flux("api", "prod", "aaa1111", 50)
		h.flux("web", "prod", "aaa1111", 50)
		h.runs("prod", "Kustomization/shop/api", every, 8, silent)
		h.runs("prod", "Kustomization/shop/web", every, 8, 0)
		return h
	}

	t.Run("late", func(t *testing.T) {
		items := setup(t, 3).overdue()
		expect(t, items, "stopped api")
		i := items[0]
		if i.What != "Kustomization shop/api in prod" || i.Detail != "last heard of 3 h ago, runs every 10 min" || !strings.Contains(i.Note, "suspended or deleted") {
			t.Errorf("%+v", i)
		}
		if i.Env != "prod" || i.Cluster != "prod" || i.Source != "flux" || i.Object != "Kustomization/shop/api" || !i.Since.Equal(pnow.Add(-3*time.Hour)) || !i.Due.Equal(i.Since.Add(90*time.Minute)) {
			t.Errorf("%+v", i)
		}
	})
	t.Run("still in time", func(t *testing.T) { expect(t, setup(t, 1.4).overdue()) })
	t.Run("the whole cluster is silent", func(t *testing.T) {
		h := newHistory(t)
		h.flux("api", "prod", "aaa1111", 50)
		h.runs("prod", "Kustomization/shop/api", every, 8, 5)
		h.runs("prod", "Kustomization/shop/web", every, 8, 4.9)
		h.runs("dev", "Kustomization/shop/web", every, 8, 0)
		expect(t, h.overdue())
	})
	t.Run("after an outage", func(t *testing.T) {
		h := newHistory(t)
		h.flux("api", "prod", "aaa1111", 50)
		h.runs("prod", "Kustomization/shop/api", every, 8, 5)
		h.runs("prod", "Kustomization/shop/web", every, 8, 5)
		h.runs("prod", "Kustomization/shop/web", every, 1, 0)
		expect(t, h.overdue())
		h.runs("prod", "Kustomization/shop/web", every, 0, -1)
		later := func(in *OverdueInput) { in.Now = pnow.Add(time.Hour) }
		items := h.overdue(later)
		expect(t, items, "stopped api")
		if items[0].Detail != "last heard of 6 h ago, runs every 10 min" {
			t.Errorf("%+v", items[0])
		}
	})
	t.Run("deleted", func(t *testing.T) {
		h := setup(t, 3)
		h.flux("api", "prod", "x", 2.9, func(e *model.Event) { e.Kind, e.DedupKey = model.KindRemoval, e.DedupKey+"deleted" })
		expect(t, h.overdue())
	})
	for name, scope := range map[string]store.AggScope{
		"service": {Services: []string{"api"}, Envs: []string{"prod"}}, "environment": {Envs: []string{"prod"}}, "cluster": {Clusters: []string{"prod"}},
	} {
		t.Run("the "+name+" was recorded as gone", func(t *testing.T) {
			h := setup(t, 3)
			h.markGone(scope, 2)
			expect(t, h.overdue())
		})
	}
	for name, c := range map[string]struct {
		env, where string
		scope      store.AggScope
	}{"environment": {"qa", "qa", store.AggScope{Envs: []string{"qa"}}}, "cluster": {"", "prod", store.AggScope{Clusters: []string{"prod"}}}} {
		t.Run("without a deploy, in a gone "+name, func(t *testing.T) {
			h := setup(t, 0)
			h.flux("api", "qa", "aaa1111", 50)
			h.flux("base", c.env, "aaa1111", 50, func(e *model.Event) {
				e.Kind, e.Service, e.Cluster, e.DedupKey = model.KindReconcile, "", "prod", "flux:prod:Kustomization/shop/base:x:"
			})
			h.runs("prod", "Kustomization/shop/base", every, 8, 3)
			items := h.overdue()
			expect(t, items, "stopped flux")
			if what := items[0].What; what != "Kustomization shop/base in "+c.where {
				t.Errorf("what: %q", what)
			}
			h.markGone(c.scope, 2)
			expect(t, h.overdue())
		})
	}
	t.Run("a preview", func(t *testing.T) {
		h := setup(t, 0)
		h.flux("api", "pr-7", "aaa1111", 9, func(e *model.Event) { e.DedupKey = "flux:prod:Kustomization/pr-7/api:x:" })
		h.runs("prod", "Kustomization/pr-7/api", every, 8, 5)
		expect(t, h.overdue())
	})
	t.Run("out of scope, so nothing is known of it", func(t *testing.T) {
		h := setup(t, 0)
		h.runs("prod", "Kustomization/other/api", every, 8, 5)
		expect(t, h.overdue())
	})
	t.Run("long ago", func(t *testing.T) {
		h := setup(t, 0)
		h.flux("old", "prod", "aaa1111", 900)
		h.runs("prod", "Kustomization/shop/old", every, 800, 799)
		h.runs("prod", "Kustomization/shop/web", 24*time.Hour, 800, 0)
		expect(t, h.overdue())
	})
	t.Run("a promotion that waits for it", func(t *testing.T) {
		h := setup(t, 3)
		h.promote("api", "prod", "fff1111", "ddd1111", 2)
		items := h.overdue()
		expect(t, items, "not_deployed api", "stopped api")
		if n := items[0].Note; n != "Kustomization shop/api was last heard of 3 h ago, so it may be suspended" {
			t.Errorf("note %q", n)
		}
	})
}

// late finds what is overdue first, as the server does. It goes after what sets the scope.
func (h history) late(in *HandoffInput) {
	in.Overdue = h.overdue(func(o *OverdueInput) { o.Scope = store.AggScope{Services: in.Scope.Services, Owners: in.Scope.Owners} })
}

func TestHandoffNamesWhatIsOverdue(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 50)
	h.promote("api", "prod", "fff1111", "ddd1111", 3)
	h.deploy("worker", "staging", "ddd1111", 3, func(e *model.Event) { e.Status, e.Owner = model.StatusStarted, "jobs" })
	h.deploy("worker", "prod", "aaa1111", 400)
	h.deploy("worker", "prod", "bbb1111", 399)
	h.deploy("web", "staging", "ddd1111", 300) // which waits, but that is no trouble
	h.deploy("web", "prod", "aaa1111", 400)
	h.put("Tests #4 started (main)", 5, model.KindBuild, func(e *model.Event) { e.Status, e.Ref = model.StatusStarted, sha40("ddd1111") })
	if items := h.overdue(); len(items) != 4 {
		t.Fatalf("%+v", items)
	}
	r := h.handoff(8, h.late)
	want := `
Needs a look
- [prod] Merged, never deployed: api, sha-ddd1111 to prod, PR #70 by bob, merged 3 h ago
- Started, never finished: acme/api, Tests build, started 5 h ago
- [staging] Started, never finished: worker, deploy to staging, started 3 h ago
`
	if text := r.Text(); !strings.Contains(text, want) {
		t.Errorf("got\n%s\nwant\n%s", text, want)
	}
	for text, want := range map[string]string{
		r.Markdown():                  "- \\[prod\\] **Merged, never deployed:** api, [sha-ddd1111 to prod](https://github.com/acme/api/pull/70), PR ",
		r.SlackText(true, time.Local): "• [prod] *Merged, never deployed:* api, <https://github.com/acme/api/pull/70|sha-ddd1111 to prod>, PR #70 by bob, merged 3 h ago\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in\n%s", want, text)
		}
	}
	for name, tt := range map[string]struct {
		scope store.AggScope
		want  string
	}{
		"env": {store.AggScope{Envs: []string{"prod"}}, "api"}, "service": {store.AggScope{Services: []string{"worker"}}, "worker"},
		"owner": {store.AggScope{Owners: []string{"jobs"}}, "worker"}, "cluster": {store.AggScope{Clusters: []string{"eu"}}, ""},
	} {
		got := []string{}
		for _, i := range h.handoff(8, func(in *HandoffInput) { in.Scope = tt.scope }, h.late).Overdue {
			got = append(got, i.Subject)
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("by %s: %q, want %q", name, got, tt.want)
		}
	}
}

// Somebody suspends Flux, deploys by hand, and forgets about it.
func TestHandoffOfAHotfixWithFluxSuspended(t *testing.T) {
	const every = 10 * time.Minute
	setup := func(t *testing.T) history {
		h := newHistory(t)
		h.flux("api", "prod", "aaa1111", 50)
		h.flux("web", "prod", "aaa1111", 50)
		h.runs("prod", "Kustomization/shop/api", every, 8, 5)
		h.runs("prod", "Kustomization/shop/web", every, 8, 0)
		return h
	}
	fix := func(e *model.Event) { byHand(e); e.Payload = `{"managed_by":"Kustomization/shop/api"}` }

	h := setup(t)
	h.deploy("api", "prod", "ccc3333", 4, fix)
	r := h.handoff(8, h.late)
	if len(r.Hotfixes) != 1 || r.Hotfixes[0].Stopped == nil || len(r.Overdue) != 0 {
		t.Fatalf("hotfixes %+v, overdue %+v", r.Hotfixes, r.Overdue)
	}
	want := "- [prod] deploy api sha-ccc3333, from sha-aaa1111, Jul 20 08:00\n  By hand, and Flux may be suspended there: Kustomization shop/api in prod, last heard of 5 h ago, runs every 10 min\n"
	if text := r.Text(); !strings.Contains(text, want) || strings.Contains(text, "puts its own version back") {
		t.Errorf("got\n%s\nwant\n%s", text, want)
	}

	h = setup(t)
	h.deploy("web", "prod", "ccc3333", 4, func(e *model.Event) { byHand(e); e.Payload = `{"managed_by":"Kustomization/shop/web"}` })
	h.deploy("api", "dev", "ccc3333", 4, fix)
	r = h.handoff(8, h.late)
	if len(r.Hotfixes) != 2 || r.Hotfixes[0].Stopped != nil || r.Hotfixes[1].Stopped != nil || len(r.Overdue) != 1 {
		t.Errorf("another workload and another environment: hotfixes %+v, overdue %+v", r.Hotfixes, r.Overdue)
	}
	want = "- [prod] Stopped reconciling: api, Kustomization shop/api in prod, last heard of 5 h ago, runs every 10 min\n  It may be suspended or deleted, which Flux doesn't report\n"
	if text := r.Text(); !strings.Contains(text, want) {
		t.Errorf("got\n%s\nwant\n%s", text, want)
	}

	h = setup(t)
	h.deploy("api", "prod", "ccc3333", 4, fix)
	h.deploy("api", "prod", "ddd3333", 3) // by a pipeline
	if r = h.handoff(8, h.late); r.Hotfixes[0].Until == nil || r.Hotfixes[0].Stopped != nil || len(r.Overdue) != 1 {
		t.Errorf("replaced: hotfixes %+v, overdue %+v", r.Hotfixes, r.Overdue)
	}

	h = setup(t)
	h.promote("api", "prod", "fff1111", "ddd1111", 3)
	r = h.handoff(8, h.late)
	if len(r.Overdue) != 1 || r.Overdue[0].Check != CheckNotDeployed {
		t.Errorf("one thing to look at: %+v", r.Overdue)
	}
	want = "- [prod] Merged, never deployed: api, sha-ddd1111 to prod, PR #70 by bob, merged 3 h ago\n  Kustomization shop/api was last heard of 5 h ago, so it may be suspended\n"
	if text := r.Text(); !strings.Contains(text, want) {
		t.Errorf("got\n%s\nwant\n%s", text, want)
	}
}
