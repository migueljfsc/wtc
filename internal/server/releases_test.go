package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// A git tag gives its commit a version, from the moment that its webhook arrives.
func TestReleasesFromWebhooks(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv := New(st, Options{
		Tokens: []string{testToken}, GitHubWebhookSecret: testWebhookSecret, GitLabWebhookToken: testWebhookSecret,
	}, slog.New(slog.DiscardHandler))
	h := srv.Handler()

	deliver := func(path string, body []byte, headers map[string]string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted { // nothing to store as an event
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	github := func(event, body string) {
		t.Helper()
		deliver("/ingest/github", []byte(body), map[string]string{
			"X-Hub-Signature-256": sign(testWebhookSecret, []byte(body)), "X-GitHub-Event": event,
		})
	}
	deploy := func(service, env, image string) {
		t.Helper()
		body := fmt.Sprintf(`{"kind":"deploy","status":"succeeded","title":"d","service":%q,"env":%q,"artifact":%q}`, service, env, image)
		if rec := ask(h, http.MethodPost, "/ingest/generic", testToken, body); rec.Code != http.StatusCreated {
			t.Fatalf("deploy: %d %s", rec.Code, rec.Body)
		}
	}
	where := func(ref string) (sha string, envs []string) {
		t.Helper()
		rec := ask(h, http.MethodGet, "/api/v1/where/"+ref, testToken, "")
		var r struct {
			Sha  string
			Envs []struct{ Env string }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatalf("%s: %v", rec.Body, err)
		}
		for _, e := range r.Envs {
			envs = append(envs, e.Env)
		}
		return r.Sha, envs
	}
	const old, commit = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	tag := func(sha string) {
		t.Helper()
		github("push", `{"ref":"refs/tags/v1.4.0","after":"`+sha+`","head_commit":{"id":"`+sha+`"},"repository":{"full_name":"acme/api","default_branch":"main"},"commits":[]}`)
	}

	deploy("api", "prod", "ghcr.io/acme/api:1.4.0")
	if sha, envs := where("1.4.0"); sha != "" || len(envs) != 0 {
		t.Errorf("before the tag: %q in %q", sha, envs)
	}
	tag(old)
	tag(commit) // it was moved
	if sha, envs := where("1.4.0"); sha != commit || len(envs) != 1 {
		t.Errorf("after the tag: %q in %q", sha, envs)
	}

	// Rules can say that a service has another name than its repo.
	deploy("shop", "staging", "registry.example.com/shop:2.0.0")
	raw, err := os.ReadFile("../../testdata/gitlab/webhook/tag_push.json")
	if err != nil {
		t.Fatal(err)
	}
	body := strings.NewReplacer("refs/tags/v1.0.0", "refs/tags/v2.0.0").Replace(string(raw))
	deliver("/ingest/gitlab", []byte(body), map[string]string{"X-Gitlab-Token": testWebhookSecret, "X-Gitlab-Event": "Tag Push Hook"})
	sha, envs := where("2.0.0")
	if sha == "" || len(envs) != 0 {
		t.Errorf("of a repo with another name: %q in %q", sha, envs)
	}
	rec := ask(h, http.MethodPut, "/api/v1/config/rules", testToken, `{"rules":[{"match":{"repo":"jsmith/example"},"set":{"service":"shop"}}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("rules: %d %s", rec.Code, rec.Body)
	}
	if _, envs := where("2.0.0"); len(envs) != 1 {
		t.Errorf("once a rule gives it that name: in %q", envs)
	}
	events, _, err := st.ListEvents(t.Context(), store.Filter{})
	if err != nil || len(events) != 2 {
		t.Errorf("a tag is no event: %d, %v", len(events), err)
	}
}
