package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/store"
)

// fluxSays is a captured delivery with another time, commit and message.
func fluxSays(t *testing.T, fixture string, at time.Time, commit, message string) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(fluxFixture(t, fixture), &m); err != nil {
		t.Fatal(err)
	}
	m["timestamp"] = at.UTC().Format(time.RFC3339)
	if commit != "" {
		m["metadata"].(map[string]any)["revision"] = "main@sha1:" + commit
	}
	if message != "" {
		m["message"] = message
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

const (
	commitA = "aaaaaaa000000000000000000000000000000000"
	commitB = "bbbbbbb000000000000000000000000000000000"
	commitC = "ccccccc000000000000000000000000000000000"
)

// refs are the commits of all HelmRelease events, oldest first.
func refs(t *testing.T, st *store.Store) []string {
	t.Helper()
	events, _, err := st.ListEvents(t.Context(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range slices.Backward(events) {
		if e.Artifact != "" {
			out = append(out, e.Ref)
		}
	}
	return out
}

func TestHelmReleaseGetsItsCommit(t *testing.T) {
	const (
		changed  = "kustomization_changed_release.json"
		values   = "kustomization_changed_values.json"
		upgraded = "helmrelease_upgrade_same_chart.json"
	)
	start := time.Now().Add(-time.Hour)
	type delivery struct {
		after           time.Duration
		fixture, commit string
		message         string
	}
	for name, tt := range map[string]struct {
		deliveries []delivery
		want       []string
	}{
		"in order": {
			[]delivery{{0, changed, commitA, ""}, {5 * time.Second, upgraded, "", ""}, {time.Minute, changed, commitB, ""}, {65 * time.Second, upgraded, "", ""}},
			[]string{commitA, commitB},
		},
		"every delivery twice": {
			[]delivery{
				{0, changed, commitA, ""}, {0, changed, commitA, ""}, {5 * time.Second, upgraded, "", ""}, {5 * time.Second, upgraded, "", ""},
				{time.Minute, changed, commitB, ""}, {5 * time.Second, upgraded, "", ""}, {time.Minute, changed, commitB, ""}, {65 * time.Second, upgraded, "", ""},
			},
			[]string{commitA, commitB},
		},
		"the upgrade first": {
			[]delivery{{0, upgraded, "", ""}, {time.Second, changed, commitA, ""}, {time.Minute, upgraded, "", ""}, {time.Minute, values, commitB, "ConfigMap/apps/api configured"}},
			[]string{commitA, commitB},
		},
		"another release": {
			[]delivery{{0, changed, commitA, "HelmRelease/apps/web configured"}, {5 * time.Second, upgraded, "", ""}},
			[]string{""},
		},
		"another namespace's values": {
			[]delivery{{0, changed, commitA, ""}, {time.Second, upgraded, "", ""}, {time.Minute, values, commitB, "ConfigMap/shop/api configured"}, {2 * time.Minute, upgraded, "", ""}},
			[]string{commitA, commitA},
		},
		"applied halfway": {
			[]delivery{{0, changed, commitA, ""}, {time.Second, upgraded, "", ""}, {time.Minute, "kustomization_changed_release_partly.json", commitB, ""}, {2 * time.Minute, upgraded, "", ""}},
			[]string{commitA, commitB},
		},
		"deleted and installed again": {
			[]delivery{
				{0, changed, commitA, ""}, {time.Second, upgraded, "", ""}, {time.Minute, "kustomization_deleted_release.json", commitB, "HelmRelease/apps/api deleted"},
				{2 * time.Minute, changed, commitC, "HelmRelease/apps/api created"}, {3 * time.Minute, upgraded, "", ""},
			},
			[]string{commitA, commitC},
		},
	} {
		t.Run(name, func(t *testing.T) {
			ts, st := newFluxTestServer(t, 10*time.Minute)
			for _, d := range tt.deliveries {
				body := fluxSays(t, d.fixture, start.Add(d.after), d.commit, d.message)
				if resp, rbody := postFlux(t, ts.URL, body, fluxSign(body)); resp.StatusCode >= 300 {
					t.Fatalf("%+v: %d %s", d, resp.StatusCode, rbody)
				}
			}
			if got := refs(t, st); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// What a Kustomization changed isn't in the ledger, as before: its outcome is.
func TestAppliedChangesAreNoEvents(t *testing.T) {
	ts, st := newFluxTestServer(t, 0)
	body := fluxFixture(t, "kustomization_changed_release.json")
	resp, rbody := postFlux(t, ts.URL, body, fluxSign(body))
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("%d %s", resp.StatusCode, rbody)
	}
	if events, _, err := st.ListEvents(t.Context(), store.Filter{}); err != nil || len(events) != 0 {
		t.Errorf("%+v, %v", events, err)
	}
}

// The manifests come from an OCI registry, and so does the chart.
func TestFluxFromOCI(t *testing.T) {
	const commit = "fba91e8bf8d0180b6e1c4f6f173e25663b8a23a9"
	ts, st := newFluxTestServer(t, 10*time.Minute)
	for _, f := range []string{"kustomization_oci_progressing.json", "kustomization_oci.json", "helmrelease_oci_upgraded.json", "kustomization_oci_no_origin.json"} {
		body := fluxFixture(t, f)
		if resp, rbody := postFlux(t, ts.URL, body, fluxSign(body)); resp.StatusCode >= 300 {
			t.Fatalf("%s: %d %s", f, resp.StatusCode, rbody)
		}
	}
	events, _, err := st.ListEvents(t.Context(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range events {
		got[e.Title] = e.Ref
	}
	want := map[string]string{
		"Kustomization flux-system/apps: ReconciliationSucceeded":  commit,
		"HelmRelease default/api: UpgradeSucceeded":                commit,
		"Kustomization prod/shop-nothing: ReconciliationSucceeded": "",
	}
	if !maps.Equal(got, want) {
		t.Errorf("commits %q, want %q", got, want)
	}

	// The commit in a format of one's own.
	put := []byte(`{"tag_patterns":["^build-\\d+-(?P<sha>[0-9a-f]{7,40})$"]}`)
	if resp, rbody := doRequest(t, http.MethodPut, ts.URL+"/api/v1/config/tag_patterns", testToken, put); resp.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", resp.StatusCode, rbody)
	}
	var m map[string]any
	if err := json.Unmarshal(fluxFixture(t, "kustomization_oci.json"), &m); err != nil {
		t.Fatal(err)
	}
	m["timestamp"] = "2026-12-26T16:00:00Z"
	meta := m["metadata"].(map[string]any)
	meta["revision"], meta["originRevision"] = "latest@sha256:"+strings.Repeat("c", 64), "build-42-ccccccc"
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	postFlux(t, ts.URL, body, fluxSign(body))
	latest, _, err := st.ListEvents(t.Context(), store.Filter{Limit: 1})
	if err != nil || len(latest) != 1 || latest[0].Ref != "ccccccc" {
		t.Errorf("%+v, %v", latest, err)
	}
}

// An entry from before Flux or wtc knew the commit gets it when Flux repeats itself.
func TestFluxFromOCICommitLater(t *testing.T) {
	ts, st := newFluxTestServer(t, 0)
	send := func(fixture, origin, at string) {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(fluxFixture(t, fixture), &m); err != nil {
			t.Fatal(err)
		}
		m["timestamp"] = at
		meta := m["metadata"].(map[string]any)
		if delete(meta, "originRevision"); origin != "" {
			meta["originRevision"] = origin
		}
		body, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if resp, rbody := postFlux(t, ts.URL, body, fluxSign(body)); resp.StatusCode >= 300 {
			t.Fatalf("%d %s", resp.StatusCode, rbody)
		}
	}
	only := func(ref, artifact string) {
		t.Helper()
		events, _, err := st.ListEvents(t.Context(), store.Filter{})
		if err != nil || len(events) != 1 || events[0].Ref != ref || (events[0].Artifact != "") != (artifact != "") || events[0].TS.Hour() != 15 {
			t.Errorf("%+v, %v; want one of 15:00 with ref %q and artifact %q", events, err, ref, artifact)
		}
	}
	send("kustomization_oci.json", "", "2026-12-26T15:00:00Z")
	only("", "a digest")
	send("kustomization_oci.json", "v1.2.0", "2026-12-26T16:00:00Z")
	only("", "a digest")
	send("kustomization_oci.json", commitA, "2026-12-26T17:00:00Z")
	only(commitA, "")
	send("kustomization_oci.json", commitB, "2026-12-26T18:00:00Z") // never changes again
	only(commitA, "")
}
