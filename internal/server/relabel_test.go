package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

type relabelServer struct {
	t   *testing.T
	srv *Server
	st  *store.Store
	url string
}

func clusterRule(cluster, env string) normalize.Rule {
	return normalize.Rule{Match: normalize.RuleMatch{Cluster: cluster}, Set: normalize.RuleSet{Env: env}}
}

// newRelabelServer has a build, and a deploy in each of two clusters.
func newRelabelServer(t *testing.T, rules ...normalize.Rule) *relabelServer {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	engine, err := normalize.NewEngine(rules)
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range []normalize.Facts{{Source: "github", Repo: "acme/api"}, {Source: "flux", Cluster: "eu-1"}, {Source: "flux", Cluster: "eu-2"}} {
		at := time.Now().Add(time.Duration(i-10) * time.Minute)
		ev := &model.Event{ID: model.NewID(), TS: at, IngestedAt: at, Source: model.Source(f.Source), Kind: model.KindDeploy,
			Status: model.StatusSucceeded, Service: "api", Cluster: f.Cluster, Title: "event " + f.Source + f.Cluster, DedupKey: f.Source + f.Cluster}
		if err := engine.Apply(ev, f); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	srv := New(st, Options{Tokens: []string{testToken}, ReadTokens: []string{"look"}, Engine: normalize.NewEngineHolder(engine), Rules: rules}, slog.New(slog.DiscardHandler))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &relabelServer{t, srv, st, ts.URL}
}

func (r *relabelServer) ask(method, path, token string, rules []normalize.Rule, want int, into any) {
	r.t.Helper()
	var body []byte
	if rules != nil {
		var err error
		if body, err = json.Marshal(map[string]any{"rules": rules}); err != nil {
			r.t.Fatal(err)
		}
	}
	resp, got := doRequest(r.t, method, r.url+path, token, body)
	if resp.StatusCode != want {
		r.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, got)
	}
	if into != nil {
		if err := json.Unmarshal(got, into); err != nil {
			r.t.Fatalf("%v: %s", err, got)
		}
	}
}

func (r *relabelServer) envs(want ...string) {
	r.t.Helper()
	events, _, err := r.st.ListEvents(r.t.Context(), store.Filter{})
	if err != nil {
		r.t.Fatal(err)
	}
	var got []string
	for _, e := range events {
		got = append(got, e.Env)
	}
	slices.Reverse(got)
	if !slices.Equal(got, want) {
		r.t.Errorf("environments %q, want %q", got, want)
	}
}

func TestRulesGoForStoredEvents(t *testing.T) {
	r := newRelabelServer(t, clusterRule("eu-1", "staging"))
	r.envs("", "staging", "")

	rules := []normalize.Rule{clusterRule("eu-1", "qa"), clusterRule("eu-2", "prod")}
	var look store.Relabelling
	r.ask(http.MethodPost, "/api/v1/config/rules/preview", testToken, rules, http.StatusOK, &look)
	if look.Checked != 3 || look.Changed != 2 || len(look.Changes) != 2 ||
		look.Changes[0].Field != "env" || look.Changes[0].To != "prod" || look.Changes[0].Example.Title != "event fluxeu-2" {
		t.Errorf("%+v", look)
	}
	r.envs("", "staging", "")

	var cfg ConfigResponse
	r.ask(http.MethodPut, "/api/v1/config/rules", testToken, rules, http.StatusOK, &cfg)
	if cfg.Relabelling {
		t.Error("still at it")
	}
	r.envs("", "qa", "prod")
	r.ask(http.MethodDelete, "/api/v1/config/rules", testToken, nil, http.StatusOK, nil)
	r.envs("", "staging", "")

	r.ask(http.MethodPost, "/api/v1/config/rules/preview", testToken, []normalize.Rule{{Set: normalize.RuleSet{Env: "{{"}}}, http.StatusBadRequest, nil)
	// Only the events show that this pattern is none.
	r.ask(http.MethodPost, "/api/v1/config/rules/preview", testToken, []normalize.Rule{{Set: normalize.RuleSet{Env: `{{ regexReplace .Cluster "(" "" }}`}}}, http.StatusBadRequest, nil)
	r.ask(http.MethodPost, "/api/v1/config/rules/preview", "look", rules, http.StatusForbidden, nil)
	r.ask(http.MethodPost, "/api/v1/config/rules/preview", testToken, []normalize.Rule{}, http.StatusOK, &look)
	if look.Changed != 1 || look.Changes[0].From != "staging" || look.Changes[0].To != "" {
		t.Errorf("without rules: %+v", look)
	}
}

// Rules of the config file changed while wtc was down.
func TestRulesOfTheFileGoForStoredEvents(t *testing.T) {
	r := newRelabelServer(t, clusterRule("eu-1", "staging"))
	engine, err := normalize.NewEngine([]normalize.Rule{clusterRule("eu-2", "prod")})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(r.st, Options{Engine: normalize.NewEngineHolder(engine)}, slog.New(slog.DiscardHandler))
	srv.Relabel(t.Context())
	r.envs("", "", "prod")
}

func TestSavingRulesDoesNotWaitForever(t *testing.T) {
	r := newRelabelServer(t)
	r.srv.relabelWait = time.Millisecond
	r.srv.labels.Lock() // a ledger that takes long
	var cfg ConfigResponse
	r.ask(http.MethodPut, "/api/v1/config/rules", testToken, []normalize.Rule{clusterRule("eu-2", "prod")}, http.StatusOK, &cfg)
	if !cfg.Relabelling {
		t.Error("nothing says that it's still at it")
	}
	r.envs("", "", "")
	r.srv.labels.Unlock()
	for deadline := time.Now().Add(5 * time.Second); cfg.Relabelling; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never done")
		}
		r.ask(http.MethodGet, "/api/v1/config", testToken, nil, http.StatusOK, &cfg)
	}
	r.envs("", "", "prod")
}
