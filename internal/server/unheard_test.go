package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/store"
)

// unheard is what doctor says about Flux objects that never report.
func unheard(t *testing.T, url string) []store.Unheard {
	t.Helper()
	_, body := doRequest(t, http.MethodGet, url+"/api/v1/doctor", testToken, nil)
	var r store.DoctorReport
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return r.Unheard
}

// An Alert lists namespaces one by one, so new ones get forgotten.
func TestDoctorNamesFluxObjectsThatNeverReport(t *testing.T) {
	const parent = "Kustomization/flux-system/apps"
	s := newFluxStory(t, 10*time.Minute) // two hours ago
	s.post(
		say{0, parent, "a", "Progressing", "HelmRelease/shop/api created\nHelmRelease/shop/web created\nHelmRelease/shop/old created\nKustomization/billing/invoices created\nHelmRelease/tools/bot created\nDeployment/shop/cart created"},
		say{time.Minute, parent, "a", fine, finished},
		say{2 * time.Minute, "Kustomization/billing/invoices", "a", fine, finished},
		say{3 * time.Minute, parent, "b", "Progressing", "HelmRelease/shop/old deleted\nHelmRelease/shop/api configured\nHelmRelease/tools/bot deleted"},
		say{4 * time.Minute, parent, "b", fine, finished},
		say{119 * time.Minute, parent, "c", "Progressing", "HelmRelease/fresh/api created"},
		say{119 * time.Minute, parent, "c", fine, finished},
	)
	got := unheard(t, s.url)
	if len(got) != 1 || got[0].Cluster != "dev" || got[0].Kind != "HelmRelease" || got[0].Namespace != "shop" ||
		!slices.Equal(got[0].Objects, []string{"api", "web"}) || !got[0].Since.Equal(s.start.Add(time.Minute)) {
		t.Errorf("%+v", got)
	}

	// One word from the namespace is enough: the Alert has it.
	s.post(say{118 * time.Minute, "HelmRelease/shop/web", "1.0.0", "InstallSucceeded", "Helm install succeeded"})
	if got := unheard(t, s.url); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// What the scope leaves out can't be heard of.
func TestDoctorKnowsTheScope(t *testing.T) {
	ts, st := newScopedFluxServer(t, "Kustomization")
	s := &fluxStory{t, ts.URL, st, time.Now().Add(-2 * time.Hour).Truncate(time.Second), 0}
	s.post(
		say{0, "Kustomization/flux-system/apps", "a", "Progressing", "HelmRelease/shop/api created\nKustomization/billing/invoices created"},
		say{time.Minute, "Kustomization/flux-system/apps", "a", fine, finished},
	)
	if got := unheard(t, s.url); len(got) != 1 || got[0].Kind != "Kustomization" || got[0].Namespace != "billing" {
		t.Errorf("%+v", got)
	}
}
