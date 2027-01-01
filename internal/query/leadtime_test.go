package query

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func leadGroup(groups []LeadTimeGroup, env string) *LeadTimeGroup {
	for i := range groups {
		if groups[i].Env == env {
			return &groups[i]
		}
	}
	return nil
}

func leadTimes(t *testing.T, st *store.Store, scope store.AggScope) []LeadTimeGroup {
	t.Helper()
	r, err := DORA(context.Background(), st, resolver(t), DORAInput{Since: t0.Add(-time.Hour), Until: t0.Add(4 * time.Hour), Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	return r.LeadTime
}

// The seed's demo-api change (built at t0) reaches dev at +3m, staging at +12m,
// and prod at +2h5m. Lead time to each env is that offset from the build.
func TestLeadTime(t *testing.T) {
	st := seed(t)
	lt := leadTimes(t, st, store.AggScope{})

	want := map[string]float64{
		"dev":     (3 * time.Minute).Seconds(),
		"staging": (12 * time.Minute).Seconds(),
		"prod":    (2*time.Hour + 5*time.Minute).Seconds(),
	}
	if len(lt) != len(want) {
		t.Fatalf("got %d env groups, want %d: %+v", len(lt), len(want), lt)
	}
	for env, secs := range want {
		g := leadGroup(lt, env)
		if g == nil {
			t.Fatalf("missing lead-time group for %s", env)
		}
		if g.Samples != 1 {
			t.Errorf("%s samples = %d, want 1", env, g.Samples)
		}
		if g.MedianSeconds == nil || *g.MedianSeconds != secs {
			t.Errorf("%s median = %v, want %v", env, g.MedianSeconds, secs)
		}
		// One sample: p90 equals the median.
		if g.P90Seconds == nil || *g.P90Seconds != secs {
			t.Errorf("%s p90 = %v, want %v", env, g.P90Seconds, secs)
		}
	}
}

// A change with no build/merge/push in the window (only a deploy) can't be
// timed, so it yields no lead-time sample.
func TestLeadTimeNoIntent(t *testing.T) {
	st := seed(t)
	// demo-web only ever has deploys in the seed (no build/merge carrying its
	// sha), so it never appears in the lead-time output.
	lt := leadTimes(t, st, store.AggScope{Services: []string{"demo-web"}})
	if len(lt) != 0 {
		t.Errorf("demo-web has no timeable change, got %+v", lt)
	}
}

// The env scope narrows which envs report lead time.
func TestLeadTimeScopedEnv(t *testing.T) {
	st := seed(t)
	lt := leadTimes(t, st, store.AggScope{Envs: []string{"prod"}})
	if len(lt) != 1 || lt[0].Env != "prod" {
		t.Fatalf("env=prod scope => %+v, want prod only", lt)
	}
}

func TestPercentile(t *testing.T) {
	xs := []float64{10, 20, 30, 40, 50}
	if got := percentile(xs, 0.5); got != 30 {
		t.Errorf("median = %v, want 30", got)
	}
	if got := percentile(xs, 0.9); got != 46 { // between 40 and 50, 0.9*(4)=3.6
		t.Errorf("p90 = %v, want 46", got)
	}
	if got := percentile(nil, 0.5); got != 0 {
		t.Errorf("empty = %v, want 0", got)
	}
	if got := percentile([]float64{7}, 0.9); got != 7 {
		t.Errorf("single = %v, want 7", got)
	}
}

// Flux applies a change of settings within minutes, which says nothing about how long the
// others wait for a release.
func TestLeadTimeIsThatOfImages(t *testing.T) {
	const prod = "infrastructure/flux/prod/api/"
	settings := func(o overlays, sha string, hours float64) {
		o.pr("9", "settings "+sha, "bob", sha, hours, touching(prod+"values.yaml"))
		o.apply(sha, hours-0.1, "prod")
	}
	lead := func(h history, scope store.AggScope) (out []string) {
		t.Helper()
		r, err := DORA(t.Context(), h.st, h.resolver(), DORAInput{Since: pnow.Add(-72 * time.Hour), Until: pnow, Scope: scope})
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range r.LeadTime {
			took := "-"
			if g.MedianSeconds != nil {
				took = (time.Duration(*g.MedianSeconds) * time.Second).String()
			}
			out = append(out, fmt.Sprintf("%s %d in %s, %d applied", g.Env, g.Samples, took, g.Applied))
		}
		return out
	}

	o := overlays{newHistory(t)}
	o.pr("1", "list orders", "ana", "aaa0001", 200, touching("src/orders.go")) // long before the period
	o.tag("v0.5.0", "aaa0001")
	o.bump("bbb0001", "api", "prod", 45, prod+"helmrelease.yaml=0.4.0>0.5.0")
	o.apply("bbb0001", 44, "prod")
	settings(o, "ccc0001", 40)
	settings(o, "ccc0002", 39)
	o.pr("3", "the network", "carol", "ddd0001", 30, func(e *model.Event) { e.Repo, e.Service, e.Env = "acme/platform", "network", "ops" })
	o.deploy("network", "ops", "ddd0001", 29, manifests("ddd0001"), func(e *model.Event) { e.Repo = "acme/platform" })
	if got := lead(o.history, store.AggScope{}); !slices.Equal(got, []string{"ops 1 in 1h0m0s, 0 applied", "prod 1 in 156h0m0s, 2 applied"}) {
		t.Errorf("%q", got)
	}

	// A week without a release isn't a fast one.
	o = overlays{newHistory(t)}
	o.pr("1", "list orders", "ana", "aaa0001", 200, touching("src/orders.go"))
	o.tag("v0.5.0", "aaa0001")
	o.bump("bbb0001", "api", "prod", 190, prod+"helmrelease.yaml=0.4.0>0.5.0")
	o.apply("bbb0001", 189, "prod")
	settings(o, "ccc0001", 40)
	if got := lead(o.history, store.AggScope{}); !slices.Equal(got, []string{"prod 0 in -, 1 applied"}) {
		t.Errorf("only settings: %q", got)
	}
}
