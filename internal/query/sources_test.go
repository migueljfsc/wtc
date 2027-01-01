package query

import (
	"cmp"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// source lets a Flux source fail for the first time some hours ago, and for the last time
// until hours ago. It belongs to the environment that is called like its cluster.
func (h history) source(cluster, object string, from, until float64, muts ...func(*model.Event)) {
	h.t.Helper()
	h.put(object+" "+cluster, from, model.KindReconcile, func(e *model.Event) {
		e.Source, e.Repo, e.Status, e.Cluster, e.Env = model.SourceFlux, "", model.StatusFailed, cluster, cluster
		e.DedupKey = "flux:" + cluster + ":" + object + "::GitOperationFailed:" + model.FormatTS(e.TS)
		e.Payload = `{"message":"couldn't find remote ref \"refs/heads/nope\"","revision":""}`
		if until < from {
			e.CountAttempt(pnow.Add(-time.Duration(until*float64(time.Hour))), "")
		}
		for _, m := range muts {
			m(e)
		}
	})
}

// forGood is an error that Flux doesn't try again after.
func forGood(e *model.Event) {
	e.DedupKey = strings.Replace(e.DedupKey, "GitOperationFailed", "URLInvalid", 1)
}

func TestOverdueNotUpdated(t *testing.T) {
	const shop = "ImageUpdateAutomation/flux-system/shop"
	talking := func(in *OverdueInput) { in.Heard = map[Stream]time.Time{{"flux", "dev"}: pnow} }

	h := newHistory(t)
	h.source("dev", shop, 3, 0.1, func(e *model.Event) { e.Service = "shop" })
	items := h.overdue(talking)
	expect(t, items, "not_updated shop")
	if i := items[0]; i.What != "ImageUpdateAutomation flux-system/shop in dev" || i.Detail != "failing for 3 h" || i.Env != "dev" || i.Object != shop || i.Reason == "" {
		t.Errorf("%+v", i)
	}
	h.put("push", 0.05, model.KindPush, func(e *model.Event) {
		e.Source, e.Cluster, e.Env, e.Service, e.DedupKey = model.SourceFlux, "dev", "dev", "shop", "flux:dev:"+shop+":af10abe:Succeeded:"+model.FormatTS(e.TS)
	})
	for _, i := range h.overdue(talking) {
		if i.Check == CheckNotUpdated {
			t.Errorf("it pushed something: %+v", i)
		}
	}

	h = newHistory(t) // it is no reason for a promotion that doesn't arrive
	h.flux("shop", "dev", "aaa1111", 50)
	h.source("dev", shop, 3, 0.1, func(e *model.Event) { e.Service = "shop" })
	h.promote("shop", "dev", "fff1111", "ddd1111", 2)
	items = h.overdue(talking)
	expect(t, items, "not_deployed shop", "not_updated shop")
	if items[0].Note != "" {
		t.Errorf("note %q", items[0].Note)
	}

	because := func(reason string) func(*model.Event) {
		return func(e *model.Event) {
			e.Service, e.DedupKey = reason, strings.Replace(e.DedupKey, "GitOperationFailed", reason, 1)
		}
	}
	h = newHistory(t)
	h.source("dev", shop+"-1", 9, 9, because("RemovedTemplateField")) // Flux waits for a change of these
	h.source("dev", shop+"-2", 8, 8, because("AccessDenied"))
	h.source("dev", shop+"-3", 7, 6) // and somebody deleted this
	h.source("dev", "ImagePolicy/flux-system/shop", 5, 4, because("AccessDenied"))
	expect(t, h.overdue(talking), "not_updated RemovedTemplateField", "not_updated AccessDenied")
}

func TestOverdueNotFetched(t *testing.T) {
	const repo = "GitRepository/shop/api"
	as := func(svc string) func(*model.Event) { return func(e *model.Event) { e.Service = svc } }
	worked := func(e *model.Event) { e.Status = model.StatusSucceeded }
	// Whether other things in prod were heard of a moment ago, stored or not.
	talking := func(in *OverdueInput) { in.Heard = map[Stream]time.Time{{"flux", "prod"}: pnow} }

	t.Run("failing", func(t *testing.T) {
		h := newHistory(t)
		h.source("prod", repo, 3, 0.1, as("api"))
		items := h.overdue(talking)
		expect(t, items, "not_fetched api")
		i := items[0]
		if i.What != "GitRepository shop/api in prod" || i.Detail != "failing for 3 h" || i.Reason != `couldn't find remote ref "refs/heads/nope"` || i.Note != "" {
			t.Errorf("%+v", i)
		}
		if i.Env != "prod" || i.Cluster != "prod" || i.Source != "flux" || i.Object != repo || !i.Since.Equal(pnow.Add(-3*time.Hour)) || !i.Due.Equal(i.Since.Add(15*time.Minute)) {
			t.Errorf("%+v", i)
		}
	})
	t.Run("in no environment", func(t *testing.T) {
		h := newHistory(t)
		h.source("arn:aws:eks:eu-west-1:1:cluster/prod", repo, 3, 0.1, func(e *model.Event) { e.Env = "" })
		items := h.overdue()
		expect(t, items, "not_fetched flux")
		if items[0].What != "GitRepository shop/api in arn:aws:eks:eu-west-1:1:cluster/prod" || items[0].Object != repo {
			t.Errorf("%+v", items[0])
		}
	})
	t.Run("not for long", func(t *testing.T) {
		h := newHistory(t)
		h.source("prod", repo, 0.2, 0.1)
		expect(t, h.overdue(talking))
	})
	t.Run("works again", func(t *testing.T) {
		h := newHistory(t)
		h.source("prod", repo, 9, 8)
		h.source("prod", repo, 7.9, 7.9, worked)
		h.source("prod", "GitRepository/shop/web", 9, 8)
		h.source("prod", "GitRepository/shop/web", 7, 7, worked)
		h.source("prod", "GitRepository/shop/web", 6, 0.1, as("web"))
		h.source("dev", repo, 5, 0.1, as("api"))
		expect(t, h.overdue(talking), "not_fetched web", "not_fetched api")
	})
	t.Run("fails for another reason now", func(t *testing.T) {
		h := newHistory(t)
		h.source("prod", repo, 3, 3, func(e *model.Event) { e.CountAttempt(pnow, "authentication required") })
		if items := h.overdue(talking); len(items) != 1 || items[0].Reason != "authentication required" {
			t.Errorf("%+v", items)
		}
	})
	t.Run("something else that failed", func(t *testing.T) {
		h := newHistory(t)
		h.source("prod", "Kustomization/shop/api", 3, 0.1)
		h.source("prod", "HelmRelease/shop/api", 3, 0.1)
		expect(t, h.overdue(talking))
	})

	// Flux says neither that one was suspended nor that it was deleted by hand.
	t.Run("silent since", func(t *testing.T) {
		h := newHistory(t)
		h.source("prod", repo, 9, 2, as("api"))
		expect(t, h.overdue(talking))
		expect(t, h.overdue(), "not_fetched api") // like the whole cluster
		h.flux("web", "prod", "aaa1111", 0.5)
		expect(t, h.overdue())

		h = newHistory(t)
		h.source("prod", repo, 9, 9, as("api")) // it worked again, but that was sent first
		h.source("prod", "GitRepository/shop/web", 0.9, 0.9, as("web"))
		expect(t, h.overdue(talking), "not_fetched web")
	})
	t.Run("nothing that Flux tries again", func(t *testing.T) {
		h := newHistory(t)
		h.source("prod", repo, 9, 9, as("api"), forGood)
		h.source("prod", "HelmChart/shop/shop-web", 8, 7, as("web"), forGood) // there were other new charts
		expect(t, h.overdue(talking), "not_fetched api", "not_fetched web")
	})
	t.Run("deleted by a Kustomization", func(t *testing.T) {
		h := newHistory(t)
		h.source("prod", repo, 9, 9, as("api"), forGood)
		h.source("prod", "GitRepository/shop/api-docs", 9, 9, as("docs"), forGood)
		h.source("dev", repo, 9, 9, as("api"), forGood)
		h.flux("apps", "prod", "aaa1111", 8, func(e *model.Event) {
			e.Payload = `{"changes":["Deployment/shop/web configured","GitRepository/shop/api deleted"]}`
		})
		expect(t, h.overdue(talking), "not_fetched api", "not_fetched docs")
		h.flux("apps", "dev", "aaa1111", 10, func(e *model.Event) { e.Payload = `{"changes":["GitRepository/shop/api deleted"]}` })
		if items := h.overdue(talking); len(items) != 2 || items[0].Env != "dev" {
			t.Errorf("there again since: %+v", items)
		}
	})
	for name, c := range map[string]struct {
		svc, env string
		scope    store.AggScope
	}{
		"service": {"api", "prod", store.AggScope{Services: []string{"api"}, Envs: []string{"prod"}}}, "environment": {"charts", "prod", store.AggScope{Envs: []string{"prod"}}},
		"cluster": {"", "", store.AggScope{Clusters: []string{"eu"}}},
	} {
		t.Run("the "+name+" was recorded as gone", func(t *testing.T) {
			h := newHistory(t)
			in := func(env string) func(*model.Event) { return func(e *model.Event) { e.Env, e.Cluster = env, "eu" } }
			h.flux("api", "prod", "aaa1111", 50, in("prod"))
			h.flux("web", "prod", "aaa1111", 50, in("prod"))
			h.flux("api", "qa", "aaa1111", 50, in("qa"))
			h.source("eu", repo, 9, 9, as(c.svc), in(c.env), forGood)
			expect(t, h.overdue(), "not_fetched "+cmp.Or(c.svc, "flux"))
			h.markGone(c.scope, 2)
			expect(t, h.overdue())
		})
	}
	t.Run("a preview", func(t *testing.T) {
		h := newHistory(t)
		h.source("prod", repo, 3, 0.1, func(e *model.Event) { e.Env = "pr-7" })
		expect(t, h.overdue(talking))
	})
	t.Run("a promotion that waits for it", func(t *testing.T) {
		h := newHistory(t)
		h.flux("api", "prod", "aaa1111", 50)
		h.source("prod", repo, 3, 0.1, as("api"))
		h.promote("api", "prod", "fff1111", "ddd1111", 2)
		items := h.overdue(talking)
		expect(t, items, "not_deployed api", "not_fetched api")
		if n := items[0].Note; n != "Flux has not been able to fetch GitRepository shop/api for 3 h" {
			t.Errorf("note %q", n)
		}

		h.runs("prod", "Kustomization/shop/api", 10*time.Minute, 8, 5)
		h.runs("prod", "Kustomization/shop/web", 10*time.Minute, 8, 0)
		items = h.overdue(talking)
		expect(t, items, "not_deployed api", "not_fetched api", "stopped api")
		if n := items[0].Note; !strings.Contains(n, "Kustomization shop/api was last heard of") { // which wouldn't apply it
			t.Errorf("note %q", n)
		}
	})
}

// Flux makes a HelmChart for each HelmRelease. If there is no such version, only that says so.
func TestOverdueChartOfARelease(t *testing.T) {
	const chart = "HelmChart/flux-system/shop-eu-api"
	release := func(h history, hours float64, muts ...func(*model.Event)) {
		h.deploy("api", "prod", "aaa1111", hours, append([]func(*model.Event){func(e *model.Event) {
			e.Cluster, e.Owner, e.DedupKey = "prod", "core", "flux:prod:HelmRelease/shop-eu/api:1.2.3:UpgradeSucceeded:"+model.FormatTS(e.TS)
		}}, muts...)...)
	}
	named := func(e *model.Event) { e.Service = "shop-eu-api" }

	h := newHistory(t)
	h.source("prod", chart, 3, 3, named, forGood)
	expect(t, h.overdue(), "not_fetched shop-eu-api")

	h = newHistory(t)
	release(h, 900)
	h.source("prod", chart, 3, 3, named, forGood)
	items := h.overdue()
	expect(t, items, "not_fetched api")
	if i := items[0]; i.Service != "api" || i.Owner != "core" || i.Env != "prod" || i.What != "HelmChart flux-system/shop-eu-api in prod" || i.Ref != "" {
		t.Errorf("%+v", i)
	}

	release(h, 2, func(e *model.Event) { e.Status = model.StatusFailed })
	expect(t, h.overdue(), "not_fetched api")
	release(h, 1, func(e *model.Event) { e.Kind = model.KindRemoval })
	expect(t, h.overdue())

	h = newHistory(t)
	h.source("prod", chart, 3, 3, named, forGood)
	h.flux("apps", "prod", "aaa1111", 2, func(e *model.Event) { e.Payload = `{"changes":["HelmRelease/shop-eu/api deleted"]}` })
	expect(t, h.overdue()) // one that never got as far as to say something
}

func TestHandoffNamesWhatCantBeFetched(t *testing.T) {
	h := newHistory(t)
	h.source("prod", "GitRepository/shop/api", 3, 0.1, func(e *model.Event) { e.Service = "api" })
	r := h.handoff(8, h.late)
	want := "\nNeeds a look\n- [prod] Can't be fetched: api, GitRepository shop/api in prod, failing for 3 h\n  Why: couldn't find remote ref \"refs/heads/nope\"\n"
	if text := r.Text(); !strings.Contains(text, want) {
		t.Errorf("got\n%s\nwant\n%s", text, want)
	}
	if len(r.Failures) != 0 {
		t.Errorf("a failed deploy: %+v", r.Failures)
	}
	if text := r.SlackText(false, time.Local); strings.Contains(text, "Why") || !strings.Contains(text, "failing for 3 h") {
		t.Errorf("without reasons:\n%s", text)
	}

	h.source("prod", "GitRepository/shop/api", 0.05, 0.05, func(e *model.Event) { e.Status = model.StatusSucceeded })
	if text := h.handoff(8, h.late).Text(); !strings.Contains(text, "Nothing fires, is broken") {
		t.Errorf("it works again:\n%s", text)
	}
}
