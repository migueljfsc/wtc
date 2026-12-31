package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// about is a captured delivery that another Kustomization sent.
func about(t *testing.T, fixture, name, uid, message string) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(fluxSays(t, fixture, time.Now(), "", message), &m); err != nil {
		t.Fatal(err)
	}
	object := m["involvedObject"].(map[string]any)
	object["name"], object["uid"] = name, uid
	m["metadata"].(map[string]any)["cluster"] = "dev"
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFluxSaysWhenItRunsNext(t *testing.T) {
	ts, st := newFluxTestServer(t, 10*time.Minute)
	post := func(body []byte) {
		t.Helper()
		if resp, data := postFlux(t, ts.URL, body, fluxSign(body)); resp.StatusCode >= http.StatusBadRequest {
			t.Fatalf("%d %s", resp.StatusCode, data)
		}
	}
	expect := func(why string, want ...string) {
		t.Helper()
		all, err := st.Reconcilers(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, r := range all {
			if r.Cluster != "dev" || time.Since(r.Heard) > time.Minute {
				t.Errorf("%+v", r)
			}
			got = append(got, r.Object+" "+r.Every.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", why, got, want)
		}
	}
	const (
		worked  = "kustomization_reconcile_succeeded.json"
		changed = "kustomization_changed_deployment.json"
		ended   = "kustomization_finalized.json"
		echo    = "kustomization_finalized_echo.json"
	)
	post(about(t, worked, "api", "1", "Reconciliation finished in 1s, next run in 10m0s"))
	post(about(t, worked, "web", "2", "Reconciliation finished in 1s, next run in 1h0m0s"))
	post(fluxFixture(t, "helmrelease_upgrade_v9.json"))
	expect("two Kustomizations", "Kustomization/flux-system/api 10m0s", "Kustomization/flux-system/web 1h0m0s")

	post(about(t, changed, "apps", "3", "Kustomization/flux-system/web deleted"))
	expect("deleted by another", "Kustomization/flux-system/api 10m0s")

	post(about(t, ended, "api", "1", "Deployment/shop/api deleted"))
	expect("deleted")
	post(about(t, echo, "api", "1", "Reconciliation finished in 1ms, next run in 10m0s"))
	expect("its last word")
	post(about(t, worked, "api", "4", "Reconciliation finished in 1s, next run in 5m0s"))
	expect("a new one with the same name", "Kustomization/flux-system/api 5m0s")
}

// A Kustomization that stops while the others go on shows up as overdue, even though each
// of its messages before that was a repeat and never stored.
func TestFluxStopsReconciling(t *testing.T) {
	srv, h := newAccessServer(t)
	now := time.Now()
	for _, n := range []struct {
		ago    time.Duration
		object string
	}{{3 * time.Hour, "Kustomization/shop/api"}, {time.Minute, "Kustomization/shop/web"}} {
		for at := now.Add(-3 * time.Hour); !at.After(now.Add(-n.ago)); at = at.Add(10 * time.Minute) {
			if _, err := srv.store.NoteReconciler(t.Context(), "prod", n.object, 10*time.Minute, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, _, err := srv.store.Ingest(t.Context(), &model.Event{
		ID: model.NewID(), TS: now.Add(-50 * time.Hour), IngestedAt: now, Source: model.SourceFlux, Kind: model.KindDeploy, Status: model.StatusSucceeded,
		Env: "prod", Cluster: "prod", Service: "api", Title: "deploy", DedupKey: "flux:prod:Kustomization/shop/api:main:Reconciled:1",
	}); err != nil {
		t.Fatal(err)
	}
	rec := ask(h, http.MethodGet, "/api/v1/handoff?since="+model.FormatTS(now.Add(-time.Hour)), readToken, "")
	var r struct {
		Overdue []struct{ Check, Subject, Object string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatalf("%v in %s", err, rec.Body)
	}
	if len(r.Overdue) != 1 || r.Overdue[0].Check != "stopped" || r.Overdue[0].Subject != "api" || r.Overdue[0].Object != "Kustomization/shop/api" {
		t.Errorf("%+v", r.Overdue)
	}
}
