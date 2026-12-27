package server

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// brokenStore is a server whose database is gone.
func brokenStore(t *testing.T) *httptest.Server {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(st, Options{Tokens: []string{testToken}}, slog.New(slog.DiscardHandler)).Handler())
	t.Cleanup(ts.Close)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return ts
}

// A failing database is the server's fault. It must not look like a missing
// event or a bad request.
func TestStorageFailureIsServerError(t *testing.T) {
	ts := brokenStore(t)
	for _, path := range []string{"/around?id=x", "/blast?id=x", "/explain/x", "/stats/activity"} {
		if resp, body := doRequest(t, http.MethodGet, ts.URL+"/api/v1"+path, testToken, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("%s = %d %s, want 500", path, resp.StatusCode, body)
		}
	}
}

func TestMissingEventIsNotFound(t *testing.T) {
	ts := newTestServer(t)
	for _, path := range []string{"/around?id=x", "/blast?id=x", "/explain/x"} {
		if resp, body := doRequest(t, http.MethodGet, ts.URL+"/api/v1"+path, testToken, nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s = %d %s, want 404", path, resp.StatusCode, body)
		}
	}
	if resp, _ := doRequest(t, http.MethodGet, ts.URL+"/api/v1/stats/activity?bucket=week", testToken, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown bucket = %d, want 400", resp.StatusCode)
	}
}

// The container image has no temp directory.
func TestBackupWithoutTempDir(t *testing.T) {
	testdb.NeedsSQLite(t)
	ts := newTestServer(t)
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	if resp, body := doRequest(t, http.MethodGet, ts.URL+"/api/v1/backup", testToken, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("backup = %d %s, want 200", resp.StatusCode, body)
	}
}

// Shutdown waits for open requests, and a live stream never ends by itself.
func TestShutdownEndsStreams(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	srv := New(st, Options{Tokens: []string{testToken}}, slog.New(slog.DiscardHandler))
	ts := httptest.NewUnstartedServer(srv.Handler())
	ts.Config.RegisterOnShutdown(srv.Stop)
	ts.Start()
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/stream", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := ts.Config.Shutdown(ctx); err != nil {
		t.Errorf("shutdown with an open stream: %v", err)
	}
}

// A delivery that couldn't be stored must not count as seen: the sender tries
// again within the suppression window, and that retry is the only copy left.
func TestSuppressionAfterStorageFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wtc.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ts := httptest.NewServer(New(st, Options{FluxHMACKey: testFluxKey, FluxSuppression: time.Hour},
		slog.New(slog.DiscardHandler)).Handler())
	defer ts.Close()

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	body := []byte(`{"involvedObject":{"kind":"Kustomization","namespace":"flux-system","name":"api"},
		"severity":"info","reason":"ReconciliationSucceeded","message":"done",
		"timestamp":"2026-07-14T10:00:00Z","metadata":{"revision":"main@sha1:abc1234"}}`)
	exec(`CREATE TRIGGER full BEFORE INSERT ON events BEGIN SELECT RAISE(FAIL, 'disk full'); END`)
	if resp, b := postFlux(t, ts.URL, body, fluxSign(body)); resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("first delivery = %d %s, want 500", resp.StatusCode, b)
	}
	exec(`DROP TRIGGER full`)
	if resp, b := postFlux(t, ts.URL, body, fluxSign(body)); resp.StatusCode != http.StatusCreated {
		t.Errorf("retry = %d %s, want 201", resp.StatusCode, b)
	}
}

// An export that breaks off must not look like a complete file.
func TestExportFailureIsVisible(t *testing.T) {
	ts := brokenStore(t)
	if resp, _ := doRequest(t, http.MethodGet, ts.URL+"/api/v1/export", testToken, nil); resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("export without a database = %d, want 500", resp.StatusCode)
	}

	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	live := httptest.NewServer(New(st, Options{Tokens: []string{testToken}}, slog.New(slog.DiscardHandler)).Handler())
	defer live.Close()
	for i := range 3000 { // several pages, more than the socket buffers hold
		if _, _, err := st.Ingest(context.Background(), &model.Event{
			ID: model.NewID(), TS: time.Now(), IngestedAt: time.Now(), Source: model.SourceGeneric,
			Kind: model.KindManual, Status: model.StatusSucceeded, Title: strings.Repeat("x", 5000), DedupKey: strconv.Itoa(i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, live.URL+"/api/v1/export", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := io.Copy(io.Discard, resp.Body); err == nil {
		t.Errorf("read %d bytes of a broken export without an error", n)
	}
}

func TestFeedFiltersLikeEvents(t *testing.T) {
	ts := newTestServer(t)
	for _, env := range []string{"dev", "staging", "prod"} {
		body := []byte(`{"kind":"deploy","status":"succeeded","env":"` + env + `","owner":"team-` + env + `","title":"to ` + env + `"}`)
		if resp, b := doRequest(t, http.MethodPost, ts.URL+"/ingest/generic", testToken, body); resp.StatusCode != http.StatusCreated {
			t.Fatalf("ingest = %d %s", resp.StatusCode, b)
		}
	}
	_, feed := doRequest(t, http.MethodGet, ts.URL+"/feed?env=staging,prod", testToken, nil)
	if got := strings.Count(string(feed), "<entry>"); got != 2 {
		t.Errorf("env=staging,prod gave %d entries, want 2", got)
	}
	if resp, _ := doRequest(t, http.MethodGet, ts.URL+"/feed?since=yesterday", testToken, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad since = %d, want 400", resp.StatusCode)
	}
}
