package query

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// waits lets a Flux object say every 5 minutes that a dependency isn't ready, from and until
// some hours ago.
func (h history) waits(cluster, object, reason string, from, until float64, muts ...func(*model.Blocked)) {
	h.t.Helper()
	at := func(n float64) time.Time { return pnow.Add(-time.Duration(n * float64(time.Hour))) }
	for t := at(from); !t.After(at(until)); t = t.Add(5 * time.Minute) {
		b := model.Blocked{Cluster: cluster, Object: object, Reason: reason, Env: cluster, Service: object[strings.LastIndex(object, "/")+1:], Heard: t}
		for _, m := range muts {
			m(&b)
		}
		if err := h.st.NoteBlocked(h.t.Context(), b); err != nil {
			h.t.Fatal(err)
		}
	}
}

func TestOverdueBlocked(t *testing.T) {
	const api, web, cart, infra = "Kustomization/shop/api", "Kustomization/shop/web", "Kustomization/shop/cart", "Kustomization/shop/infra"
	fails := func(h history, object string, hours float64) {
		h.put(object, hours, model.KindDeploy, func(e *model.Event) {
			e.Source, e.Cluster, e.Env, e.Status, e.Repo = model.SourceFlux, "prod", "prod", model.StatusFailed, ""
			e.DedupKey = "flux:prod:" + object + ":main@sha1:x:HealthCheckFailed:" + model.FormatTS(e.TS)
		})
	}

	t.Run("one", func(t *testing.T) {
		h := newHistory(t)
		h.waits("prod", api, "", 2, 0, func(b *model.Blocked) { b.Owner = "shop" })
		items := h.overdue()
		expect(t, items, "blocked api")
		i := items[0]
		if i.What != "Kustomization shop/api in prod" || i.Detail != "for 2 h" || i.Object != api || i.Env != "prod" || i.Owner != "shop" || i.Source != "flux" || i.Cluster != "prod" ||
			!i.Since.Equal(pnow.Add(-2*time.Hour)) || !i.Due.Equal(i.Since.Add(15*time.Minute)) || len(i.Places)+len(i.Objects) != 0 {
			t.Errorf("%+v", i)
		}
		if i.Note != "Flux doesn't report which one; flux get ks -n shop api does" || i.Reason != "" {
			t.Errorf("note %q, reason %q", i.Note, i.Reason)
		}
	})
	t.Run("not for long", func(t *testing.T) {
		h := newHistory(t)
		h.waits("prod", api, "", 0.2, 0)
		expect(t, h.overdue())
	})
	t.Run("it went on without a word", func(t *testing.T) {
		h := newHistory(t)
		h.waits("prod", api, "", 2, 0.3)
		expect(t, h.overdue())
	})
	t.Run("a preview", func(t *testing.T) {
		h := newHistory(t)
		h.waits("prod", api, "", 2, 0, func(b *model.Blocked) { b.Env = "pr-7" })
		expect(t, h.overdue())
	})
	t.Run("without an environment", func(t *testing.T) {
		h := newHistory(t)
		h.waits("prod", api, "", 2, 0, func(b *model.Blocked) { b.Env, b.Service = "", "" })
		items := h.overdue()
		expect(t, items, "blocked flux")
		if items[0].What != "Kustomization shop/api in prod" {
			t.Errorf("%+v", items[0])
		}
	})

	t.Run("many wait for the same", func(t *testing.T) {
		h := newHistory(t)
		h.waits("prod", api, "", 2, 0)
		h.waits("prod", web, "", 3, 0)
		h.waits("prod", cart, "", 1, 0, func(b *model.Blocked) { b.Owner = "checkout" })
		h.waits("prod", "Kustomization/shop/docs", "", 1, 0)
		h.waits("prod", "Kustomization/shop/late", "", 0.1, 0)
		h.waits("dev", api, "", 1, 0)
		fails(h, infra, 4)
		fails(h, web, 5) // which waits now
		fails(h, "Kustomization/shop/fine", 5)
		h.flux("fine", "prod", "aaa1111", 4)
		items := h.overdue()
		expect(t, items, "blocked flux", "blocked api")
		i := items[0]
		if i.What != "Kustomizations shop/api, shop/cart, shop/docs +1 in prod" || i.Detail != "for 3 h" || i.Service != "" || i.Object != "" ||
			strings.Join(i.Objects, " ") != strings.Join([]string{api, cart, "Kustomization/shop/docs", web}, " ") {
			t.Errorf("%+v", i)
		}
		if i.Note != "Kustomization shop/infra fails there, which may be why" {
			t.Errorf("note %q", i.Note)
		}
		if len(i.Places) != 4 || i.Places[1] != (model.Place{Env: "prod", Cluster: "prod", Service: "cart", Owner: "checkout"}) {
			t.Errorf("places %+v", i.Places)
		}

		// The key stays while others come and go.
		for name, scope := range map[string]store.AggScope{"web": {Services: []string{"web"}}, "checkout": {Owners: []string{"checkout"}}, "two": {Services: []string{"docs", "web"}}, "none": {Services: []string{"infra"}}} {
			some := h.overdue(func(in *OverdueInput) { in.Scope = scope })
			switch name {
			case "web":
				expect(t, some, "blocked web")
				if some[0].Key != i.Key || some[0].Object != web {
					t.Errorf("%+v", some[0])
				}
			case "checkout":
				expect(t, some, "blocked cart")
			case "two":
				expect(t, some, "blocked flux")
				if some[0].What != "Kustomizations shop/docs, shop/web in prod" {
					t.Errorf("%+v", some[0])
				}
			default:
				expect(t, some)
			}
		}
		ignore, err := CompileOverdueIgnore([]OverdueIgnore{{Check: CheckBlocked, Service: "docs"}, {Env: "dev"}})
		if err != nil {
			t.Fatal(err)
		}
		some := h.overdue(func(in *OverdueInput) { in.Ignore = ignore })
		expect(t, some, "blocked flux")
		if slices.Contains(some[0].Objects, "Kustomization/shop/docs") || len(some[0].Objects) != 3 || some[0].Key != i.Key {
			t.Errorf("%+v", some[0])
		}
	})
	t.Run("two fail", func(t *testing.T) {
		h := newHistory(t)
		h.waits("prod", api, "", 2, 0)
		fails(h, infra, 4)
		fails(h, "Kustomization/shop/db", 3)
		if n := h.overdue()[0].Note; n != "Kustomizations shop/db, shop/infra fail there, which may be why" {
			t.Errorf("note %q", n)
		}
	})
	t.Run("the dependency is suspended", func(t *testing.T) {
		h := newHistory(t)
		h.flux("infra", "prod", "aaa1111", 50)
		h.runs("prod", infra, 10*time.Minute, 8, 5)
		h.runs("prod", web, 10*time.Minute, 8, 0)
		h.flux("base", "dev", "aaa1111", 50)
		h.runs("dev", "Kustomization/shop/base", 10*time.Minute, 8, 5)
		h.runs("dev", web, 10*time.Minute, 8, 0)
		h.waits("prod", api, "", 2, 0)
		items := h.overdue()
		expect(t, items, "blocked api", "stopped base", "stopped infra")
		if n := items[0].Note; n != "Kustomization shop/infra stopped reconciling, which may be why" {
			t.Errorf("note %q", n)
		}
	})

	t.Run("HelmReleases say for which", func(t *testing.T) {
		const redis = "dependency 'shop/redis' is not ready"
		h := newHistory(t)
		h.waits("prod", "HelmRelease/shop/api", redis, 2, 0)
		h.waits("prod", "HelmRelease/shop/web", redis, 2, 0)
		h.waits("prod", "HelmRelease/shop/cart", "dependency 'shop/kafka' is not ready", 1, 0)
		h.waits("prod", api, "", 0.5, 0)
		fails(h, infra, 4)
		items := h.overdue()
		expect(t, items, "blocked flux", "blocked cart", "blocked api")
		if i := items[0]; i.What != "HelmReleases shop/api, shop/web in prod" || i.Note != redis || i.Reason != "" {
			t.Errorf("%+v", i)
		}
	})

	t.Run("a promotion that waits for it", func(t *testing.T) {
		h := newHistory(t)
		h.flux("api", "prod", "aaa1111", 50)
		h.flux("web", "prod", "aaa1111", 50)
		h.promote("api", "prod", "fff1111", "ddd1111", 2)
		h.waits("prod", api, "", 2.5, 0)
		h.waits("prod", web, "", 2.5, 0)
		items := h.overdue()
		expect(t, items, "not_deployed api", "blocked flux")
		if n := items[0].Note; n != "Kustomization shop/api has been waiting for a dependency for 2 h" || items[0].Object != api {
			t.Errorf("%+v", items[0])
		}
		r := h.handoff(8, func(in *HandoffInput) { in.Scope = store.AggScope{Envs: []string{"prod"}} }, h.late)
		want := "- [prod] Held up by a dependency: flux, Kustomizations shop/api, shop/web in prod, for 2 h\n"
		if text := r.Text(); !strings.Contains(text, want) {
			t.Errorf("got\n%s\nwant\n%s", text, want)
		}
	})
}
