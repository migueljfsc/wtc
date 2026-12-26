package github

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// The merged pull request of the fixtures, but with overlays of two environments in it.
func promotionPoller(t *testing.T) (*Poller, *store.Store) {
	t.Helper()
	pr, err := os.ReadFile(filepath.Join(fixtureDir, "pull_request_merged.json"))
	if err != nil {
		t.Fatal(err)
	}
	list, _ := json.Marshal([]json.RawMessage{pr})
	files, _ := json.Marshal([]prFile{
		{Filename: "infrastructure/overlays/staging/k.yaml", Status: "modified", Patch: "-  newTag: v1\n+  newTag: v2"},
		{Filename: "infrastructure/overlays/prod/k.yaml", Status: "modified", Patch: "-  newTag: v0\n+  newTag: v1"},
	})
	mux := http.NewServeMux()
	serve := func(path string, body []byte) {
		mux.HandleFunc("GET /repos/migueljfsc/wtc/"+path, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	}
	serve("actions/runs", []byte(`{"workflow_runs":[]}`))
	serve("commits", []byte(`[]`))
	serve("pulls", list)
	serve("pulls/1/files", files)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "wtc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rule := func(env string) normalize.Rule {
		return normalize.Rule{
			Match: normalize.RuleMatch{Source: "github", Paths: []string{"infrastructure/overlays/" + env + "/**"}},
			Set:   normalize.RuleSet{Env: env, Service: "api"},
		}
	}
	engine, err := normalize.NewEngine([]normalize.Rule{rule("staging"), rule("prod")})
	if err != nil {
		t.Fatal(err)
	}
	old := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := st.SetPollWatermark(t.Context(), "migueljfsc/wtc", "prs", old); err != nil {
		t.Fatal(err)
	}
	return NewPoller(NewClient("test-token", srv.URL), st, normalize.NewEngineHolder(engine),
		[]string{"migueljfsc/wtc"}, time.Minute, 0, "", slog.New(slog.DiscardHandler)), st
}

const placedTags = `{"image_bumps":[` +
	`{"file":"infrastructure/overlays/staging/k.yaml","old":"v1","new":"v2","env":"staging","service":"api"},` +
	`{"file":"infrastructure/overlays/prod/k.yaml","old":"v0","new":"v1","env":"prod","service":"api"}]}`

func TestPollerPlacesEveryTag(t *testing.T) {
	p, st := promotionPoller(t)
	p.Sweep(t.Context())
	bumps, err := st.ImageBumps(t.Context(), time.Time{})
	if err != nil || len(bumps) != 1 || bumps[0].Payload != placedTags || bumps[0].Env != "staging" {
		t.Errorf("%v %+v", err, bumps)
	}
	for _, env := range []string{"staging", "prod"} {
		if found, _, err := st.ListEvents(t.Context(), store.Filter{Envs: []string{env}}); err != nil || len(found) != 1 {
			t.Errorf("%s: %v %+v", env, err, found)
		}
	}
}

// The webhook tells of a merge first, and can't know its files.
func TestPollerAddsTagsToWebhookEvents(t *testing.T) {
	p, st := promotionPoller(t)
	raw, err := os.ReadFile(filepath.Join(fixtureDir, "pull_request_merged.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pr restPullRequest
	if err := json.Unmarshal(raw, &pr); err != nil {
		t.Fatal(err)
	}
	ev, facts := NormalizeMergedPR(pr, "migueljfsc/wtc", time.Now())
	if err := p.Ingest(t.Context(), normalize.EventFacts{Event: ev, Facts: facts}); err != nil {
		t.Fatal(err)
	}
	p.Sweep(t.Context())
	all, _, err := st.ListEvents(t.Context(), store.Filter{Kinds: []string{string(model.KindMerge)}})
	if err != nil || len(all) != 1 {
		t.Fatal(err, all)
	}
	if all[0].Payload != placedTags || all[0].Env != "staging" || all[0].Service != "api" {
		t.Errorf("%q %q %s", all[0].Env, all[0].Service, all[0].Payload)
	}
}
