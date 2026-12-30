package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/config"
	"github.com/migueljfsc/wtc/internal/ingest/poll"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// A source that is set up but doesn't get through must not just be missing.
func TestDoctorNamesSourcesThatDontWork(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	polls := poll.NewStatus()
	since := time.Now().Add(-time.Minute)
	polls.Swept("github", time.Minute, []poll.Failure{
		{Repo: "acme/api", Err: errors.New("HTTP 401: Bad credentials")},
		{Repo: "acme/web", Err: errors.New("HTTP 401: Bad credentials")},
	}, since)
	polls.Swept("gitlab", time.Minute, nil, since)
	srv := New(st, Options{
		Tokens: []string{testToken}, FluxHMACKey: "right", Polls: polls,
		Rules: []normalize.Rule{
			{Match: normalize.RuleMatch{Source: "flux", Cluster: "prod-eu"}, Set: normalize.RuleSet{Env: "prod"}},
			{Match: normalize.RuleMatch{Source: "flux", Cluster: "prod-us"}, Set: normalize.RuleSet{Env: "prod"}},
			{Match: normalize.RuleMatch{Cluster: "prod-us", ObjectKind: "HelmRelease"}, Set: normalize.RuleSet{Env: "prod"}},
			{Match: normalize.RuleMatch{Source: "flux", Cluster: "dev-*"}, Set: normalize.RuleSet{Env: "dev"}},
			{Match: normalize.RuleMatch{Source: "argocd", Cluster: "other"}, Set: normalize.RuleSet{Env: "dev"}},
		},
		ConfigView: config.View{Sources: config.SourcesView{
			GitHub: config.GitHubView{PollerEnabled: true},
			Flux:   config.FluxView{HMACKey: config.Mask},
		}},
	}, slog.New(slog.DiscardHandler))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doctor := func() (r store.DoctorReport) {
		t.Helper()
		_, body := doRequest(t, http.MethodGet, ts.URL+"/api/v1/doctor", testToken, nil)
		if err := json.Unmarshal(body, &r); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		return r
	}

	r := doctor()
	if len(r.PollFailures) != 1 {
		t.Fatalf("poll failures %+v", r.PollFailures)
	}
	f := r.PollFailures[0]
	if f.Source != "github" || !f.Since.Equal(since) || !slices.Equal(f.Repos, []string{"acme/api", "acme/web"}) || f.LastError != "HTTP 401: Bad credentials" {
		t.Errorf("poll failure %+v", f)
	}
	if !slices.Equal(r.Waiting, []string{"github", "flux"}) {
		t.Errorf("waiting %v", r.Waiting)
	}
	if len(r.WaitingClusters) != 0 {
		t.Errorf("waiting for %v, although all of flux is", r.WaitingClusters)
	}
	if len(r.Refused) != 0 {
		t.Errorf("refused %+v before any delivery", r.Refused)
	}

	post := func(path, token string, want int) {
		t.Helper()
		if resp, body := doRequest(t, http.MethodPost, ts.URL+path, token, []byte(`{}`)); resp.StatusCode != want {
			t.Fatalf("%s: %d %s, want %d", path, resp.StatusCode, body, want)
		}
	}
	post("/ingest/flux", "", http.StatusUnauthorized) // signed with another key, or not at all
	post("/ingest/flux", "", http.StatusUnauthorized)
	post("/ingest/argocd", "", http.StatusServiceUnavailable) // sends, but nobody set it up here
	post("/ingest/alertmanager", "wrong", http.StatusUnauthorized)
	post("/ingest/webhook/made-up-name", "", http.StatusNotFound) // anyone can invent names
	doRequest(t, http.MethodGet, ts.URL+"/api/v1/events", "wrong", nil)

	got := map[string]store.SourceError{}
	for _, e := range doctor().Refused {
		got[e.Source] = e
	}
	if len(got) != 3 {
		t.Fatalf("refused %+v", got)
	}
	if e := got["flux"]; e.Count != 2 || !strings.Contains(e.LastError, "sources.flux.hmac_key") || time.Since(e.LastAt) > time.Minute {
		t.Errorf("flux %+v", e)
	}
	if e := got["argocd"]; e.Count != 1 || !strings.Contains(e.LastError, "sources.argocd.webhook_secret") {
		t.Errorf("argocd %+v", e)
	}
	if e := got["alertmanager"]; e.Count != 1 || e.LastError != "invalid bearer token" {
		t.Errorf("alertmanager %+v", e)
	}

	// Once something arrived, the source isn't waited for any more.
	ev := &model.Event{ID: "01JZZZZZZZZZZZZZZZZZZZZZZZ", Source: model.SourceFlux, Kind: model.KindDeploy, Status: model.StatusSucceeded, Cluster: "prod-eu", Title: "x", TS: time.Now(), IngestedAt: time.Now(), DedupKey: "x"}
	if _, _, err := st.Ingest(t.Context(), ev); err != nil {
		t.Fatal(err)
	}
	r = doctor()
	if !slices.Equal(r.Waiting, []string{"github"}) {
		t.Errorf("waiting %v after a flux event", r.Waiting)
	}
	if !slices.Equal(r.WaitingClusters, []string{"prod-us"}) {
		t.Errorf("waiting for clusters %v", r.WaitingClusters)
	}
}

// Last week's trouble is over.
func TestSourceErrorsAreForgottenAfterADay(t *testing.T) {
	tr := newSourceErrors()
	now := time.Now()
	tr.record("flux", "old", now.Add(-25*time.Hour))
	if got := tr.snapshot(now); len(got) != 0 {
		t.Errorf("%+v", got)
	}
	tr.record("flux", "new", now)
	if got := tr.snapshot(now); len(got) != 1 || got[0].Count != 1 || got[0].LastError != "new" {
		t.Errorf("%+v, want a new count", got)
	}
}
