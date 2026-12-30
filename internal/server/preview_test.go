package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/store"
)

// Previews run in the cluster of dev here, and must not be taken for it.
func TestPreviewsAreNotDev(t *testing.T) {
	ts, st := newFluxTestServer(t, 10*time.Minute)
	for _, name := range []string{"helmrelease_preview_installed.json", "helmrelease_preview_upgraded.json", "helmrelease_preview_uninstalled.json", "kustomization_preview_pinned.json"} {
		body := fluxFixture(t, name)
		if resp, rbody := postFlux(t, ts.URL, body, fluxSign(body)); resp.StatusCode >= 300 {
			t.Fatalf("%s: %d %s", name, resp.StatusCode, rbody)
		}
	}
	events, _, err := st.ListEvents(t.Context(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range slices.Backward(events) {
		got = append(got, strings.Join([]string{string(e.Kind), e.Env, e.Ref[:7]}, " "))
	}
	if want := []string{"deploy pr-12 1111111", "deploy pr-12 3333333", "removal pr-12 3333333", "deploy pr-21 fb3b01b"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// Two objects under one name overwrite each other in every view.
func TestDoctorNamesServicesThatAreSeveralThings(t *testing.T) {
	s := newFluxStory(t, 10*time.Minute)
	conflicts := func() []store.Conflict {
		t.Helper()
		_, body := doRequest(t, http.MethodGet, s.url+"/api/v1/doctor", testToken, nil)
		var r store.DoctorReport
		if err := json.Unmarshal(body, &r); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		return r.Conflicts
	}
	deploy := func(after time.Duration, object string) {
		s.post(say{after, object, "a", "Progressing", "Deployment/x/web configured"}, say{after + time.Second, object, "a", fine, finished})
	}
	deploy(0, "Kustomization/shop/web")
	deploy(time.Minute, "Kustomization/shop/api")
	if got := conflicts(); len(got) != 0 {
		t.Errorf("%+v", got)
	}
	deploy(2*time.Minute, "Kustomization/feat-12-cart/web")
	deploy(3*time.Minute, "Kustomization/feat-13-login/web")
	got := conflicts()
	if want := []string{"Kustomization feat-12-cart/web", "Kustomization feat-13-login/web", "Kustomization shop/web"}; len(got) != 1 ||
		got[0].Env != "dev" || got[0].Cluster != "dev" || got[0].Service != "web" || !slices.Equal(got[0].Objects, want) {
		t.Errorf("%+v", got)
	}
	s.post(
		say{4 * time.Minute, "Kustomization/feat-12-cart/web", "a", fine, "Deployment/x/web deleted"},
		say{5 * time.Minute, "Kustomization/feat-13-login/web", "a", fine, "Deployment/x/web deleted"},
	)
	if got := conflicts(); len(got) != 0 {
		t.Errorf("after the others are gone: %+v", got)
	}
}
