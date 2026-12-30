package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func TestFluxWaitsForDependency(t *testing.T) {
	const waits = "Dependencies do not meet ready condition, retrying in 30s"
	s := newFluxStory(t, 10*time.Minute)
	blocked := func(why string, want ...string) {
		t.Helper()
		all, err := s.st.Blocked(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, b := range all {
			if b.Cluster != "dev" || time.Since(b.Since) > time.Minute || b.Heard.Before(b.Since) {
				t.Errorf("%s: %+v", why, b)
			}
			got = append(got, b.Object+" "+b.Env+" "+b.Service)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", why, got, want)
		}
	}

	// Neither has ever run, so nothing in the ledger says where they belong.
	s.post(
		say{0, kust, "a", "DependencyNotReady", waits},
		say{5 * time.Minute, kust, "a", "DependencyNotReady", waits},
		say{0, release, "1.0.0", "DependencyNotReady", "dependency 'apps/redis' is not ready"},
	)
	blocked("both wait", "HelmRelease/apps/api dev api", "Kustomization/shop/api dev api")
	if events, _, err := s.st.ListEvents(t.Context(), store.Filter{Kinds: []string{string(model.KindReconcile), string(model.KindDeploy)}}); err != nil || len(events) != 0 {
		t.Errorf("that is no event: %+v, %v", events, err)
	}

	s.post(say{6 * time.Minute, kust, "a", fine, finished})
	blocked("one goes on", "HelmRelease/apps/api dev api")
	s.post(
		say{7 * time.Minute, kust, "b", "DependencyNotReady", waits},
		say{8 * time.Minute, kust, "a", fine, finished}, // a repeat, which is news here
	)
	blocked("and again", "HelmRelease/apps/api dev api")
	s.post(say{9 * time.Minute, release, "1.0.0", "InstallFailed", "Helm install failed: timeout"})
	blocked("whatever the outcome")
	s.want("the ledger", "succeeded a Kustomization shop/api: already running", "failed  HelmRelease apps/api: InstallFailed")
}

// What waited for a HelmRelease goes on once that works, and says nothing if it has nothing to do.
func TestFluxWaitsNoMore(t *testing.T) {
	const redis, cart, kafka = "HelmRelease/apps/redis", "HelmRelease/apps/cart", "HelmRelease/apps/kafka"
	for reason, want := range map[string]string{
		"UpgradeSucceeded":   cart + " " + kafka,
		"InstallSucceeded":   cart + " " + kafka,
		"UpgradeFailed":      release + " " + cart + " " + kafka,
		"RollbackSucceeded":  release + " " + cart + " " + kafka, // it still isn't at the version that it should be
		"UninstallSucceeded": release + " " + cart + " " + kafka,
	} {
		s := newFluxStory(t, 10*time.Minute)
		s.post(
			say{0, release, "1.0.0", "DependencyNotReady", "dependency 'apps/redis' is not ready"},
			say{0, cart, "1.0.0", "DependencyNotReady", "dependency 'apps/redis' is not ready according to readyExpr eval"},
			say{0, kafka, "1.0.0", "DependencyNotReady", "dependency 'apps/zookeeper' is not ready"},
			say{time.Minute, redis, "1.0.0", reason, "Helm says so"},
		)
		all, err := s.st.Blocked(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, b := range all {
			got = append(got, b.Object)
		}
		wanted := strings.Fields(want)
		slices.Sort(wanted)
		if !slices.Equal(got, wanted) {
			t.Errorf("%s: %q wait, want %q", reason, got, wanted)
		}
	}
}

func TestFluxWaitsOutOfScope(t *testing.T) {
	ts, st := newScopedFluxServer(t, "HelmRelease")
	for _, fixture := range []string{"kustomization_waits_for_dependency.json", "helmrelease_waits_for_dependency.json"} {
		body := fluxFixture(t, fixture)
		postFlux(t, ts.URL, body, fluxSign(body))
	}
	if all, err := st.Blocked(t.Context()); err != nil || len(all) != 1 || all[0].Object != "HelmRelease/flux-system/shop" {
		t.Errorf("%+v, %v", all, err)
	}
}

// The handoff has what waits for the services that it is about.
func TestHandoffOfWhatWaits(t *testing.T) {
	srv, h := newAccessServer(t)
	now := time.Now()
	for _, svc := range []string{"api", "web", "docs"} {
		for _, ago := range []time.Duration{20 * time.Minute, 10 * time.Minute, 0} {
			b := model.Blocked{Cluster: "prod", Object: "Kustomization/shop/" + svc, Env: "prod", Service: svc, Heard: now.Add(-ago)}
			if err := srv.store.NoteBlocked(t.Context(), b); err != nil {
				t.Fatal(err)
			}
		}
	}
	for query, want := range map[string]string{
		"":                  "Kustomizations shop/api, shop/docs, shop/web in prod",
		"&service=web":      "Kustomization shop/web in prod",
		"&service=web,docs": "Kustomizations shop/docs, shop/web in prod",
		"&service=mail":     "",
	} {
		rec := ask(h, http.MethodGet, "/api/v1/handoff?since="+model.FormatTS(now.Add(-time.Hour))+query, readToken, "")
		var r struct{ Overdue []struct{ What string } }
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatalf("%v in %s", err, rec.Body)
		}
		got := ""
		for _, i := range r.Overdue {
			got += i.What
		}
		if got != want {
			t.Errorf("%q: %q, want %q", query, got, want)
		}
	}
}
