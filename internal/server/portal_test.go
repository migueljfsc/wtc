package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// newTestStore opens a throwaway store closed on cleanup.
func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return st
}

// newHTTPTest starts an httptest server for srv, closed on cleanup, and returns
// its base URL.
func newHTTPTest(t *testing.T, srv *Server) string {
	t.Helper()
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts.URL
}

func TestAPINeedsToken(t *testing.T) {
	srv, h := newAccessServer(t)
	for _, rt := range srv.apiRoutes() {
		path := "/api/v1" + strings.NewReplacer("{ref}", "abc1234", "{id}", "none").Replace(rt.path)
		if got := ask(h, rt.method, path, "", "").Code; got != http.StatusUnauthorized {
			t.Errorf("%s %s without a token = %d, want 401", rt.method, path, got)
		}
	}
	if got := ask(h, http.MethodGet, "/api/events", testToken, "").Code; got != http.StatusNotFound {
		t.Errorf("without the version = %d, want 404", got)
	}
}

func TestAuthVerify(t *testing.T) {
	ts := newTestServer(t)

	resp, body := doRequest(t, http.MethodGet, ts.URL+"/api/v1/auth/verify", testToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("verify with token = %d %s, want 200", resp.StatusCode, body)
	}
	var out struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(body, &out); err != nil || !out.OK {
		t.Fatalf("verify body = %s (err %v), want {ok:true}", body, err)
	}

	if resp, _ := doRequest(t, http.MethodGet, ts.URL+"/api/v1/auth/verify", "wrong", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("verify with bad token = %d, want 401", resp.StatusCode)
	}
}

func TestOpenAPIServed(t *testing.T) {
	ts := newTestServer(t)
	// Public, like healthz — no token needed.
	resp, body := doRequest(t, http.MethodGet, ts.URL+"/api/openapi.json", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("openapi = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("openapi content-type = %q, want application/json", ct)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("openapi is not valid JSON: %v", err)
	}
	if doc["openapi"] == nil || doc["paths"] == nil {
		t.Fatalf("openapi doc missing top-level fields: %v", doc)
	}
}

// TestOpenAPINoDrift asserts every registered /api/v1 route is documented in
// the embedded spec — the guard that a new endpoint cannot ship without its
// contract.
func TestOpenAPINoDrift(t *testing.T) {
	st := newTestStore(t)
	srv := New(st, Options{Tokens: []string{testToken}}, slog.New(slog.DiscardHandler))

	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(openapiJSON, &doc); err != nil {
		t.Fatalf("parse embedded openapi.json: %v", err)
	}
	for _, rt := range srv.apiRoutes() {
		key := "/api/v1" + rt.path
		methods, ok := doc.Paths[key]
		if !ok {
			t.Errorf("route %s %s is not documented in openapi.json (path %q missing)", rt.method, key, key)
			continue
		}
		if _, ok := methods[strings.ToLower(rt.method)]; !ok {
			t.Errorf("route %s %s is not documented (method %s missing under %q)", rt.method, key, rt.method, key)
		}
	}
}

// TestDiffMatrixAtParam covers the optional point-in-time ?at= param on both
// state-reconstruction endpoints: a bad value is a 400 (not a 500), a valid
// RFC3339 instant is accepted. The as-of logic itself is covered in store/query.
func TestDiffMatrixAtParam(t *testing.T) {
	ts := newTestServer(t)

	for _, path := range []string{
		"/api/v1/diff?a=staging&b=prod&at=not-a-time",
		"/api/v1/matrix?at=not-a-time",
	} {
		if resp, _ := doRequest(t, http.MethodGet, ts.URL+path, testToken, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", path, resp.StatusCode)
		}
	}

	for _, path := range []string{
		"/api/v1/diff?a=staging&b=prod&at=2026-06-01T00:00:00Z",
		"/api/v1/matrix?at=2026-06-01T00:00:00Z",
	} {
		if resp, _ := doRequest(t, http.MethodGet, ts.URL+path, testToken, nil); resp.StatusCode != http.StatusOK {
			t.Errorf("%s = %d, want 200", path, resp.StatusCode)
		}
	}
}

func TestStatsEndpoints(t *testing.T) {
	ts := newTestServer(t)

	// Auth is enforced.
	if resp, _ := doRequest(t, http.MethodGet, ts.URL+"/api/v1/stats/deploys", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stats without token = %d, want 401", resp.StatusCode)
	}
	// Bad bucket is a 400, not a 500.
	if resp, _ := doRequest(t, http.MethodGet, ts.URL+"/api/v1/stats/activity?bucket=week", testToken, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad bucket = %d, want 400", resp.StatusCode)
	}

	// Seed a successful prod deploy, then it should surface in both endpoints.
	dep := []byte(`{"kind":"deploy","env":"prod","service":"api","status":"succeeded","title":"deploy api","dedup_key":"stats:1"}`)
	if resp, body := doRequest(t, http.MethodPost, ts.URL+"/ingest/generic", testToken, dep); resp.StatusCode != http.StatusCreated {
		t.Fatalf("seed = %d %s", resp.StatusCode, body)
	}

	resp, body := doRequest(t, http.MethodGet, ts.URL+"/api/v1/stats/deploys", testToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deploys = %d %s", resp.StatusCode, body)
	}
	var dstats struct {
		Envs []struct {
			Env        string `json:"env"`
			Total      int    `json:"total"`
			Succeeded  int    `json:"succeeded"`
			LastStatus string `json:"last_status"`
		} `json:"envs"`
	}
	if err := json.Unmarshal(body, &dstats); err != nil {
		t.Fatal(err)
	}
	if len(dstats.Envs) != 1 || dstats.Envs[0].Env != "prod" || dstats.Envs[0].Total != 1 || dstats.Envs[0].LastStatus != "succeeded" {
		t.Fatalf("deploy stats = %+v, want one prod deploy", dstats.Envs)
	}

	resp, body = doRequest(t, http.MethodGet, ts.URL+"/api/v1/stats/activity?bucket=day", testToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activity = %d %s", resp.StatusCode, body)
	}
	var astats struct {
		Bucket  string           `json:"bucket"`
		Buckets []map[string]any `json:"buckets"`
	}
	if err := json.Unmarshal(body, &astats); err != nil {
		t.Fatal(err)
	}
	if astats.Bucket != "day" || len(astats.Buckets) == 0 {
		t.Fatalf("activity stats = %+v, want non-empty day buckets", astats)
	}
}

func TestFacetsAndActorFilter(t *testing.T) {
	ts := newTestServer(t)

	if resp, _ := doRequest(t, http.MethodGet, ts.URL+"/api/v1/facets", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("facets without token = %d, want 401", resp.StatusCode)
	}

	for _, ev := range []string{
		`{"kind":"deploy","env":"dev","cluster":"dev-a","service":"api","actor":"alice","title":"a","dedup_key":"fa:1"}`,
		`{"kind":"deploy","env":"dev","cluster":"tools","service":"web","actor":"bob","title":"b","dedup_key":"fa:2"}`,
	} {
		if resp, body := doRequest(t, http.MethodPost, ts.URL+"/ingest/generic", testToken, []byte(ev)); resp.StatusCode != http.StatusCreated {
			t.Fatalf("seed = %d %s", resp.StatusCode, body)
		}
	}

	_, body := doRequest(t, http.MethodGet, ts.URL+"/api/v1/facets", testToken, nil)
	var facets struct {
		Envs, Clusters, Services, Actors []string
	}
	if err := json.Unmarshal(body, &facets); err != nil {
		t.Fatal(err)
	}
	// Two clusters under one env: an env is a grouping, cluster stays distinct.
	if len(facets.Envs) != 1 || len(facets.Clusters) != 2 || len(facets.Services) != 2 || len(facets.Actors) != 2 {
		t.Fatalf("facets = %+v, want 1 env / 2 clusters / 2 services / 2 actors", facets)
	}

	// actor= filters to exact match.
	_, body = doRequest(t, http.MethodGet, ts.URL+"/api/v1/events?actor=alice", testToken, nil)
	var list EventsResponse
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Events) != 1 || list.Events[0].Actor != "alice" {
		t.Fatalf("actor filter returned %d events, want 1 alice", len(list.Events))
	}

	// cluster= narrows to one cluster within the shared env.
	_, body = doRequest(t, http.MethodGet, ts.URL+"/api/v1/events?cluster=tools", testToken, nil)
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Events) != 1 || list.Events[0].Cluster != "tools" {
		t.Fatalf("cluster filter returned %d events, want 1 in tools", len(list.Events))
	}
}

func TestPortal(t *testing.T) {
	srv := New(newTestStore(t), Options{Tokens: []string{testToken}, Portal: fstest.MapFS{
		"index.html":           {Data: []byte("<title>wtc</title>")},
		"assets/app-1a2b3c.js": {Data: []byte("start()")},
		"fonts/sans.woff2":     {Data: []byte("wOF2....")},
	}}, slog.New(slog.DiscardHandler))
	h := srv.Handler()
	const app = "<title>wtc</title>"
	for path, want := range map[string]struct {
		code              int
		body, kind, cache string
	}{
		"/":                     {200, app, "text/html", "no-store"},
		"/index.html":           {200, app, "text/html", "no-store"},
		"/timeline?alert=01J":   {200, app, "text/html", "no-store"}, // a page that only the browser knows
		"/services/x":           {200, app, "text/html", "no-store"},
		"/assets/app-1a2b3c.js": {200, "start()", "text/javascript", "immutable"},
		"/fonts/sans.woff2":     {200, "wOF2....", "font/woff2", "max-age=86400"},
		"/assets/app-older.js":  {404, "not found", "application/json", ""}, // the page of another version asks for it
		"/assets":               {404, "not found", "application/json", ""},
		"/api/v1/nothing":       {404, "not found", "application/json", ""}, // the app would look like an answer
		"/api/events":           {404, "not found", "application/json", ""},
		"/ingest/nobody":        {404, "not found", "application/json", ""},
	} {
		w := ask(h, http.MethodGet, path, "", "")
		if w.Code != want.code || !strings.Contains(w.Body.String(), want.body) || !strings.HasPrefix(w.Header().Get("Content-Type"), want.kind) {
			t.Errorf("%s = %d %s %s, want %+v", path, w.Code, w.Header().Get("Content-Type"), w.Body, want)
		}
		if got := w.Header().Get("Cache-Control"); (want.cache == "") != (got == "") || !strings.Contains(got, want.cache) {
			t.Errorf("%s: Cache-Control %q, want %q", path, got, want.cache)
		}
	}
	if w := ask(h, http.MethodGet, "/", "", ""); !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Errorf("the page may load anything: %v", w.Header())
	}
	if w := ask(h, http.MethodPost, "/", "", ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST / = %d", w.Code)
	}
}
