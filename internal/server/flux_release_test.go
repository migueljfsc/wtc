package server

import (
	"encoding/json"
	"net/http"
	"slices"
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
