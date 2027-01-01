package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/query"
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

// Without environments, it is about the last step on the way to production.
func TestPendingWithoutEnvs(t *testing.T) {
	_, h := newAccessServer(t)
	about := func() (from, to string, code int) {
		t.Helper()
		rec := ask(h, http.MethodGet, "/api/v1/pending", readToken, "")
		var body struct{ From, To string }
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return body.From, body.To, rec.Code
	}
	for i, env := range []string{"prod", "tools", "dev", "staging", "pr-12"} {
		if from, to, code := about(); i < 3 && code != http.StatusBadRequest || i == 3 && (from != "dev" || to != "prod") {
			t.Errorf("before %s: %q to %q, %d", env, from, to, code)
		}
		body := fmt.Sprintf(`{"kind":"deploy","status":"succeeded","title":"d","env":%q,"service":"api","dedup_key":%[1]q}`, env)
		if rec := ask(h, http.MethodPost, "/ingest/generic", testToken, body); rec.Code != http.StatusCreated {
			t.Fatalf("%d: %s", rec.Code, rec.Body)
		}
	}
	if from, to, _ := about(); from != "staging" || to != "prod" {
		t.Errorf("%q to %q, want staging to prod", from, to)
	}
}

// What a source without rules says about files counts, and so does migration_files, both
// for what is waiting and for what a deploy brought.
func TestMigrationFilesSetting(t *testing.T) {
	srv, h := newAccessServer(t)
	var err error
	if srv.migrations, err = normalize.NewMigrationFiles([]string{"schema/**"}); err != nil {
		t.Fatal(err)
	}
	post := func(body string) (id string) {
		t.Helper()
		rec := ask(h, http.MethodPost, "/ingest/generic", testToken, body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("%d: %s", rec.Code, rec.Body)
		}
		var stored struct{ ID string }
		if err := json.Unmarshal(rec.Body.Bytes(), &stored); err != nil {
			t.Fatal(err)
		}
		return stored.ID
	}
	const merge = `{"kind":"merge","status":"succeeded","repo":"acme/api","title":"%s","ref":"%s","ts":"2026-07-0%dT10:00:00Z","files":["%s"]}`
	deploy := func(env, tag string, day int) string {
		return post(fmt.Sprintf(`{"kind":"deploy","status":"succeeded","service":"api","repo":"acme/api","title":"d","env":"%s","artifact":"api:sha-%s","ts":"2026-07-0%dT12:00:00Z"}`, env, tag, day))
	}
	post(fmt.Sprintf(merge, "one", "aaaa111", 1, "main.go"))
	post(fmt.Sprintf(merge, "two", "bbbb222", 2, "schema/orders.sql"))
	deploy("prod", "aaaa111", 1)
	deploy("staging", "aaaa111", 1)
	id := deploy("staging", "bbbb222", 2)

	var waiting query.PendingReport
	if err := json.Unmarshal(ask(h, http.MethodGet, "/api/v1/pending?from=staging&to=prod", readToken, "").Body.Bytes(), &waiting); err != nil {
		t.Fatal(err)
	}
	var about query.EventReport
	if err := json.Unmarshal(ask(h, http.MethodGet, "/api/v1/events/"+id, readToken, "").Body.Bytes(), &about); err != nil {
		t.Fatal(err)
	}
	if len(waiting.Services) != 1 || about.Brought == nil {
		t.Fatalf("%+v\n%+v", waiting, about)
	}
	for _, s := range []query.PendingService{waiting.Services[0], *about.Brought} {
		if s.WithMigrations != 1 || len(s.Changes) != 1 || strings.Join(s.Changes[0].Migrations, " ") != "orders" {
			t.Errorf("%+v", s)
		}
	}
}

// What waits for prod is older than the period that somebody looks at.
func TestChangesThatWait(t *testing.T) {
	_, h := newAccessServer(t)
	post := func(body string) {
		t.Helper()
		if rec := ask(h, http.MethodPost, "/ingest/generic", testToken, body); rec.Code != http.StatusCreated {
			t.Fatalf("%d: %s", rec.Code, rec.Body)
		}
	}
	for i, sha := range []string{"aaaa111", "bbbb222"} {
		post(fmt.Sprintf(`{"kind":"merge","status":"succeeded","repo":"acme/api","title":"change %d","ref":"%s","ts":"2026-07-0%dT10:00:00Z"}`, i, sha, i+1))
		for _, env := range []string{"staging", "prod"}[:2-i] {
			post(fmt.Sprintf(`{"kind":"deploy","status":"succeeded","service":"api","repo":"acme/api","title":"d","env":"%s","artifact":"api:sha-%s","ts":"2026-07-0%dT12:00:00Z"}`, env, sha, i+1))
		}
	}
	for query, want := range map[string]string{"": "", "&waiting=false": "", "&waiting=true": "change 1"} {
		rec := ask(h, http.MethodGet, "/api/v1/changesets?since=2026-08-01T00:00:00Z"+query, readToken, "")
		var body struct{ Changesets []struct{ Title string } }
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if want == "" && len(body.Changesets) != 0 || want != "" && (len(body.Changesets) != 1 || body.Changesets[0].Title != want) {
			t.Errorf("%q: %s", query, rec.Body)
		}
	}
	if rec := ask(h, http.MethodGet, "/api/v1/changesets?waiting=maybe", readToken, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("waiting=maybe: %d", rec.Code)
	}
}
