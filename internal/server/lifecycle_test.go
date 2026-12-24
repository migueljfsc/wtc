package server

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/store"
)

// brokenStore is a server whose database is gone.
func brokenStore(t *testing.T) *httptest.Server {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "wtc.db"))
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
	ts := newTestServer(t)
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	if resp, body := doRequest(t, http.MethodGet, ts.URL+"/api/v1/backup", testToken, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("backup = %d %s, want 200", resp.StatusCode, body)
	}
}

// Shutdown waits for open requests, and a live stream never ends by itself.
func TestShutdownEndsStreams(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "wtc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	srv := New(st, Options{Tokens: []string{testToken}}, slog.New(slog.DiscardHandler))
	ts := httptest.NewUnstartedServer(srv.Handler())
	ts.Config.RegisterOnShutdown(srv.CloseStreams)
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
