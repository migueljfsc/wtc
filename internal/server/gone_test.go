package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func TestGoneIsRecordedOnce(t *testing.T) {
	srv, h := newAccessServer(t)
	for _, service := range []string{"api", "web"} {
		body := `{"kind":"deploy","status":"succeeded","env":"old","service":"` + service + `","title":"deploy","artifact":"acme/` + service + `:1.0"}`
		if w := ask(h, http.MethodPost, "/ingest/generic", testToken, body); w.Code != http.StatusCreated {
			t.Fatal(w.Code, w.Body)
		}
	}
	answer := func(method, path, token, body string, code int) GoneResponse {
		t.Helper()
		w := ask(h, method, path, token, body)
		if w.Code != code {
			t.Fatalf("%s %s = %d %s, want %d", method, path, w.Code, w.Body, code)
		}
		var r GoneResponse
		if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := answer("GET", "/api/v1/gone?env=old", readToken, "", 200); r.ID != "" || len(r.Items) != 2 || r.Items[1].Version != "1.0" {
		t.Errorf("a look: %+v", r)
	}
	removals := func() []model.Event {
		t.Helper()
		events, _, err := srv.store.ListEvents(t.Context(), store.Filter{Kinds: []string{"removal"}, Limit: 9})
		if err != nil {
			t.Fatal(err)
		}
		return events
	}
	if n := len(removals()); n != 0 {
		t.Fatalf("looking recorded %d events", n)
	}

	r := answer("POST", "/api/v1/gone", testToken, `{"envs":["old"," "],"actor":"ana","title":"moved, password=hunter2hunter2"}`, 201)
	got := removals()
	if len(got) != 1 || got[0].ID != r.ID || len(r.Items) != 2 {
		t.Fatalf("%+v, %+v", r, got)
	}
	e := got[0]
	if e.Actor != "ana" || e.Source != model.SourceManual || e.Env != "old" || len(e.Places) != 2 || time.Since(e.TS) > time.Minute || e.DedupKey != "local:"+e.ID {
		t.Errorf("%+v", e)
	}
	if e.Title != "moved, password=[REDACTED]" {
		t.Errorf("title %q", e.Title)
	}
	if r := answer("POST", "/api/v1/gone", testToken, `{"envs":["old"]}`, 200); r.ID != "" || len(r.Items) != 0 || len(removals()) != 1 {
		t.Errorf("a second time: %+v", r)
	}
	for _, body := range []string{`{}`, `{"envs":[" "]}`, `nonsense`} {
		if w := ask(h, "POST", "/api/v1/gone", testToken, body); w.Code != 400 {
			t.Errorf("%s = %d %s", body, w.Code, w.Body)
		}
	}
	if w := ask(h, "GET", "/api/v1/gone", testToken, ""); w.Code != 400 {
		t.Errorf("everything = %d %s", w.Code, w.Body)
	}
}
