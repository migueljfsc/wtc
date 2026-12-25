package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestPendingEndpoint(t *testing.T) {
	_, h := newAccessServer(t)
	for path, want := range map[string]int{
		"/api/v1/pending?from=staging&to=prod":                         http.StatusOK,
		"/api/v1/pending?from=staging&to=prod&at=2026-07-01T00:00:00Z": http.StatusOK,
		"/api/v1/pending?from=staging":                                 http.StatusBadRequest,
		"/api/v1/pending?from=prod&to=prod":                            http.StatusBadRequest,
		"/api/v1/pending?from=staging&to=prod&at=yesterday":            http.StatusBadRequest,
	} {
		rec := ask(h, http.MethodGet, path, readToken, "")
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", path, rec.Code, want)
		}
		if want != http.StatusOK {
			continue
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		// Nothing deployed: lists are still lists.
		if string(body["services"]) != "[]" || string(body["same"]) != "[]" || !strings.Contains(string(body["markdown"]), "nothing to promote") {
			t.Errorf("%s: %s", path, rec.Body)
		}
	}
}
