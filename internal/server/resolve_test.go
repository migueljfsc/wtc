package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestResolveAlert(t *testing.T) {
	srv, h := newAccessServer(t)
	began := time.Now().Add(-5 * time.Hour).UTC().Truncate(time.Second)
	record := func(kind, status, key string) string {
		t.Helper()
		w := ask(h, http.MethodPost, "/ingest/generic", testToken,
			`{"kind":"`+kind+`","status":"`+status+`","env":"prod","service":"db","title":"DiskFull: 91%","dedup_key":"`+key+`","ts":"`+began.Format(time.RFC3339)+`","details":{"runbook":"disk"}}`)
		var r IngestResponse
		if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || r.ID == "" {
			t.Fatal(w.Code, w.Body)
		}
		return r.ID
	}
	resolve := func(id, body string) ResolveResponse {
		t.Helper()
		w := ask(h, http.MethodPost, "/api/v1/events/"+id+"/resolve", testToken, body)
		var r ResolveResponse
		if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
		return r
	}

	id := record("alert", "started", "a")
	r := resolve(id, `{"actor":"ana, password=hunter2hunter2"}`)
	if e := r.Event; !r.Resolved || e.ID != id || e.Status != model.StatusSucceeded || !e.TS.Equal(began) || e.DurationMS != nil {
		t.Errorf("at an unknown time: %+v", r)
	}
	stored, err := srv.store.EventByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if by, ok := stored.EndedByHand(); !ok || by != "ana, password=[REDACTED]" || !strings.Contains(stored.Payload, "runbook") {
		t.Errorf("payload %s", stored.Payload)
	}
	if r := resolve(id, `{"actor":"bob"}`); r.Resolved || r.Event.ID != id {
		t.Errorf("a second time: %+v", r)
	}

	id = record("alert", "started", "b")
	at := began.Add(90 * time.Minute)
	if e := resolve(id, `{"at":"`+at.Format(time.RFC3339)+`"}`).Event; !e.TS.Equal(at) || e.DurationMS == nil || *e.DurationMS != 90*60_000 {
		t.Errorf("at a known time: %+v", e)
	}

	open, deploy := record("alert", "started", "c"), record("deploy", "started", "d")
	path := "/api/v1/events/" + open + "/resolve"
	for _, c := range []struct {
		path, token, body string
		code              int
		says              string
	}{
		{path, testToken, `{"at":"` + began.Add(-time.Minute).Format(time.RFC3339) + `"}`, 400, "began"},
		{path, testToken, `{"at":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}`, 400, "future"},
		{path, testToken, `nonsense`, 400, "JSON"},
		{"/api/v1/events/" + deploy + "/resolve", testToken, `{}`, 400, "a deploy, not an alert"},
		{"/api/v1/events/01KXGA0ZP6QQ9M129XYAR1KTSY/resolve", testToken, `{}`, 404, "no event"},
		{path, readToken, `{}`, 403, ""},
	} {
		if w := ask(h, http.MethodPost, c.path, c.token, c.body); w.Code != c.code || !strings.Contains(w.Body.String(), c.says) {
			t.Errorf("%s %s = %d %s, want %d %q", c.path, c.body, w.Code, w.Body, c.code, c.says)
		}
	}
	if firing, err := srv.store.Firing(t.Context()); err != nil || len(firing) != 1 || firing[0].ID != open {
		t.Errorf("firing: %+v %v", firing, err)
	}
}
