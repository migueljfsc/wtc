package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

const testFluxKey = "flux-hmac-key"

func newFluxTestServer(t *testing.T, suppression time.Duration) (*httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return startFluxTestServer(t, st, suppression), st
}

func startFluxTestServer(t *testing.T, st *store.Store, suppression time.Duration) *httptest.Server {
	t.Helper()
	engine, err := normalize.NewEngine([]normalize.Rule{
		{Match: normalize.RuleMatch{Source: "flux", Cluster: "dev"}, Set: normalize.RuleSet{Env: "dev"}},
		{Match: normalize.RuleMatch{Source: "flux", ObjectKind: "Kustomization"}, Set: normalize.RuleSet{Service: "{{ .ObjectName }}"}},
		{Match: normalize.RuleMatch{Source: "flux", ObjectKind: "HelmRelease"}, Set: normalize.RuleSet{Service: "{{ .ObjectName }}"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, Options{
		Tokens:          []string{testToken},
		FluxHMACKey:     testFluxKey,
		FluxSuppression: suppression,
		Engine:          normalize.NewEngineHolder(engine),
	}, slog.New(slog.DiscardHandler))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func fluxSign(body []byte) string {
	mac := hmac.New(sha256.New, []byte(testFluxKey))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func fluxFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../testdata/flux", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func postFlux(t *testing.T, url string, body []byte, sig string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/ingest/flux", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if sig != "" {
		req.Header.Set("X-Signature", sig)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data := make([]byte, 4096)
	n, _ := resp.Body.Read(data)
	return resp, data[:n]
}

func TestFluxIngestEndToEnd(t *testing.T) {
	ts, st := newFluxTestServer(t, 10*time.Minute)
	body := fluxFixture(t, "kustomization_reconcile_succeeded.json")
	suppressedBefore := testutil.ToFloat64(metrics.Suppressed.WithLabelValues("flux"))

	// Bad signature → 401, nothing stored.
	resp, _ := postFlux(t, ts.URL, body, "sha256=deadbeef")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad sig = %d, want 401", resp.StatusCode)
	}
	resp, _ = postFlux(t, ts.URL, body, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no sig = %d, want 401", resp.StatusCode)
	}

	// Valid → 201, event stored with rules applied.
	resp, rbody := postFlux(t, ts.URL, body, fluxSign(body))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("valid sig = %d %s, want 201", resp.StatusCode, rbody)
	}

	events, _, err := st.ListEvents(t.Context(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	ev := events[0]
	if ev.Env != "dev" {
		t.Errorf("env = %q — cluster:dev rule must map to env dev", ev.Env)
	}
	if ev.Service != "podinfo" {
		t.Errorf("service = %q — ObjectName rule must apply", ev.Service)
	}

	// Immediate replay → suppressed by the window, still one row.
	resp, rbody = postFlux(t, ts.URL, body, fluxSign(body))
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("replay = %d %s, want 202 suppressed", resp.StatusCode, rbody)
	}
	var sup map[string]string
	if err := json.Unmarshal(rbody, &sup); err != nil || sup["status"] != "suppressed" {
		t.Fatalf("replay response = %s", rbody)
	}
	events, _, _ = st.ListEvents(t.Context(), store.Filter{})
	if len(events) != 1 {
		t.Fatalf("after replay: %d rows, want 1", len(events))
	}
	// The shed replay must move the suppression counter (delta — the
	// counter is process-global).
	if got := testutil.ToFloat64(metrics.Suppressed.WithLabelValues("flux")) - suppressedBefore; got != 1 {
		t.Errorf("wtc_suppressed_total{source=\"flux\"} moved by %v, want 1", got)
	}
}

func TestFluxSuppressionDisabledStillDedups(t *testing.T) {
	// Even with the window off (0), N identical events store exactly 1 row —
	// the strict-rank upsert is the correctness backstop.
	ts, st := newFluxTestServer(t, 0)
	body := fluxFixture(t, "kustomization_artifact_failed.json")

	for range 4 {
		resp, rbody := postFlux(t, ts.URL, body, fluxSign(body))
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			t.Fatalf("ingest = %d %s", resp.StatusCode, rbody)
		}
	}
	events, _, err := st.ListEvents(t.Context(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("4 identical reconcile failures stored %d rows, want 1", len(events))
	}
	if events[0].Status != "failed" {
		t.Errorf("status = %s", events[0].Status)
	}
}

func TestFluxScopeDropsUnlisted(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// The fixture reconciles a Kustomization in namespace flux-system; deny it.
	scope, err := normalize.ScopeFilter{
		Deny: []normalize.ScopeMatch{{Namespace: "flux-system"}},
	}.Compile()
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, Options{
		Tokens:      []string{testToken},
		FluxHMACKey: testFluxKey,
		FluxScope:   scope,
	}, slog.New(slog.DiscardHandler))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	filteredBefore := testutil.ToFloat64(metrics.Filtered.WithLabelValues("flux"))
	body := fluxFixture(t, "kustomization_reconcile_succeeded.json")

	resp, rbody := postFlux(t, ts.URL, body, fluxSign(body))
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("filtered = %d %s, want 202", resp.StatusCode, rbody)
	}
	var out map[string]string
	if err := json.Unmarshal(rbody, &out); err != nil || out["status"] != "filtered" {
		t.Fatalf("response = %s, want status filtered", rbody)
	}
	events, _, err := st.ListEvents(t.Context(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("denied event stored %d rows, want 0", len(events))
	}
	if got := testutil.ToFloat64(metrics.Filtered.WithLabelValues("flux")) - filteredBefore; got != 1 {
		t.Errorf("wtc_filtered_total{source=\"flux\"} moved by %v, want 1", got)
	}
}

func TestFluxNotConfiguredFailsClosed(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	srv := httptest.NewServer(New(st, Options{}, slog.New(slog.DiscardHandler)).Handler())
	defer srv.Close()

	body := []byte(`{}`)
	resp, _ := postFlux(t, srv.URL, body, fluxSign(body))
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured = %d, want 503", resp.StatusCode)
	}
}

// Recoveries and rollbacks bring back a state that was there before. Both must be in
// the ledger, however often Flux repeats a state in between.
func TestFluxStateComesBack(t *testing.T) {
	steps := []say{
		{0, kust, "a", "Progressing", changedApi}, {0, kust, "a", fine, finished},
		{1 * time.Minute, kust, "a", fine, finished},
		{2 * time.Minute, kust, "a", "HealthCheckFailed", "x"}, {3 * time.Minute, kust, "a", "HealthCheckFailed", "x"},
		{4 * time.Minute, kust, "a", fine, finished}, {5 * time.Minute, kust, "a", fine, finished}, // recovered
		{6 * time.Minute, kust, "b", "Progressing", changedApi}, {6 * time.Minute, kust, "b", fine, finished},
		{7 * time.Minute, kust, "a", "Progressing", changedApi}, {7 * time.Minute, kust, "a", fine, finished}, // rolled back
		{8 * time.Minute, kust, "a", fine, finished},
	}
	const changed = " Kustomization shop/api: Deployment api configured"
	for _, window := range []time.Duration{0, 10 * time.Minute} {
		s := newFluxStory(t, window)
		for range 2 { // the second time as late redeliveries
			s.post(steps...)
			s.want(window.String(), "succeeded a"+changed, "failed a Kustomization shop/api: HealthCheckFailed", "succeeded a Kustomization shop/api: recovered", "succeeded b"+changed, "succeeded a"+changed)
		}
	}
}

// newScopedFluxServer takes in events about one kind of object only.
func newScopedFluxServer(t *testing.T, kind string) (*httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	scope, err := normalize.ScopeFilter{Allow: []normalize.ScopeMatch{{ObjectKind: kind}}}.Compile()
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(st, Options{Tokens: []string{testToken}, FluxHMACKey: testFluxKey, FluxScope: scope}, slog.New(slog.DiscardHandler)).Handler())
	t.Cleanup(ts.Close)
	return ts, st
}

// Flux says once more that a deleted Kustomization is fine. One that is created again
// has another uid, and can be at the same commit.
func TestFluxDeletedKustomization(t *testing.T) {
	for _, window := range []time.Duration{0, 10 * time.Minute} {
		ts, st := newFluxTestServer(t, window)
		start := time.Now().Add(-time.Hour).Truncate(time.Second)
		post := func(name string, after time.Duration, change func(body map[string]any)) {
			t.Helper()
			var body map[string]any
			if err := json.Unmarshal(fluxFixture(t, name), &body); err != nil {
				t.Fatal(err)
			}
			body["timestamp"] = start.Add(after).Format(time.RFC3339)
			if change != nil {
				change(body)
			}
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			if resp, rbody := postFlux(t, ts.URL, raw, fluxSign(raw)); resp.StatusCode >= 300 {
				t.Fatalf("%s: %d %s", name, resp.StatusCode, rbody)
			}
		}
		again := func(body map[string]any) { body["involvedObject"].(map[string]any)["uid"] = "another" }

		post("kustomization_finalized_echo.json", 0, nil)
		post("kustomization_finalized.json", time.Minute, nil)
		post("kustomization_finalized_echo.json", time.Minute+time.Second, nil)
		post("kustomization_finalized.json", time.Minute, nil) // sent again
		post("kustomization_finalized_echo.json", 2*time.Minute, again)
		post("kustomization_finalized_echo.json", 3*time.Minute, again)

		events, _, err := st.ListEvents(t.Context(), store.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range events {
			got = append(got, string(e.Kind)+" "+e.TS.Sub(start).String())
		}
		if want := []string{"deploy 2m0s", "removal 1m0s", "deploy 0s"}; !slices.Equal(got, want) {
			t.Errorf("window %s: got %q, want %q", window, got, want)
		}
	}
}
