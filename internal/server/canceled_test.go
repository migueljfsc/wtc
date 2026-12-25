package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLeavingClientIsNoServerError(t *testing.T) {
	var logged bytes.Buffer
	srv := New(newTestStore(t), Options{Tokens: []string{testToken}}, slog.New(slog.NewTextHandler(&logged, nil)))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/facets", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
	if bytes.Contains(logged.Bytes(), []byte("level=ERROR")) {
		t.Errorf("logged an error: %s", &logged)
	}
}
