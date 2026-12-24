package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const readToken = "read-token"

func newAccessServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	srv := New(newTestStore(t), Options{
		Tokens:     []string{testToken, "both"},
		ReadTokens: []string{readToken, "both"},
	}, slog.New(slog.DiscardHandler))
	srv.CloseStreams() // so the live stream ends right after it opens
	return srv, srv.Handler()
}

func ask(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// Walks the real route list, so a new route is covered from the day it's added.
func TestReadTokenLooksButDoesNotTouch(t *testing.T) {
	srv, h := newAccessServer(t)
	for _, rt := range srv.apiRoutes() {
		path := strings.NewReplacer("{ref}", "abc1234", "{id}", "none").Replace(rt.path)
		allowed := rt.method == http.MethodGet && rt.path != "/backup"
		for _, prefix := range []string{"/api", "/api/v1"} {
			got := ask(h, rt.method, prefix+path, readToken, "").Code
			if allowed && (got == http.StatusForbidden || got == http.StatusUnauthorized) {
				t.Errorf("%s %s = %d, a read token should open it", rt.method, prefix+path, got)
			}
			if !allowed && got != http.StatusForbidden {
				t.Errorf("%s %s = %d with a read token, want 403", rt.method, prefix+path, got)
			}
		}
	}

	for _, path := range []string{"/ingest/generic", "/ingest/alertmanager"} {
		w := ask(h, http.MethodPost, path, readToken, "{}")
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "read-only") {
			t.Errorf("POST %s = %d %s, want 403 saying the token is read-only", path, w.Code, w.Body)
		}
	}
	if got := ask(h, http.MethodGet, "/metrics", readToken, "").Code; got != http.StatusOK {
		t.Errorf("metrics with a read token = %d", got)
	}
}

func TestFeedTakesAReadToken(t *testing.T) {
	_, h := newAccessServer(t)
	for path, want := range map[string]int{
		"/feed?token=" + readToken: http.StatusOK,
		"/feed?token=" + testToken: http.StatusOK,
		"/feed?token=wrong":        http.StatusUnauthorized,
		"/feed?token=":             http.StatusUnauthorized,
		"/feed":                    http.StatusUnauthorized,
	} {
		if got := ask(h, http.MethodGet, path, "", "").Code; got != want {
			t.Errorf("GET %s = %d, want %d", path, got, want)
		}
	}
}

func TestVerifySaysWhatATokenMayDo(t *testing.T) {
	_, h := newAccessServer(t)
	for token, readOnly := range map[string]bool{testToken: false, readToken: true, "both": false} {
		w := ask(h, http.MethodGet, "/api/v1/auth/verify", token, "")
		var got struct {
			OK       bool  `json:"ok"`
			ReadOnly *bool `json:"read_only"`
		}
		if err := json.NewDecoder(w.Body).Decode(&got); err != nil && err != io.EOF {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || !got.OK || got.ReadOnly == nil || *got.ReadOnly != readOnly {
			t.Errorf("verify %s = %d %+v, want read_only %v", token, w.Code, got, readOnly)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/verify", nil)
	req.Header.Set("Authorization", testToken) // not a bearer token
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("a header without Bearer = %d, want 401", w.Code)
	}
	if got := ask(h, http.MethodGet, "/api/v1/auth/verify", "wrong", "").Code; got != http.StatusUnauthorized {
		t.Errorf("an unknown token = %d, want 401", got)
	}
}
