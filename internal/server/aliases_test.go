package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

// A Kustomization that has another name than its repo: doctor says which rule brings
// them together, and with it a comparison goes by the image.
func TestDoctorNamesServicesWithTwoNames(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "wtc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rules := []normalize.Rule{
		{Match: normalize.RuleMatch{Source: "flux"}, Set: normalize.RuleSet{Service: "{{ .ObjectName }}"}},
		{Match: normalize.RuleMatch{Source: "github"}, Set: normalize.RuleSet{Service: `{{ trimPrefix .Repo "acme/" }}`}},
	}
	engine, err := normalize.NewEngine(rules)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, Options{Tokens: []string{testToken}, Engine: normalize.NewEngineHolder(engine), Rules: rules}, slog.New(slog.DiscardHandler))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	at := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	event := func(source model.Source, kind model.Kind, env, ref string, f normalize.Facts, payload string) {
		t.Helper()
		at = at.Add(time.Minute)
		ev := &model.Event{
			ID: model.NewID(), TS: at, IngestedAt: at, Source: source, Kind: kind, Status: model.StatusSucceeded, Env: env,
			Ref: ref + strings.Repeat("0", 33), Title: string(kind), DedupKey: string(kind) + at.String(), Payload: payload,
		}
		f.Source = string(source)
		if err := srv.engine.Load().Apply(ev, f); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	promote := func(env, commit, from, to string) {
		t.Helper()
		event(model.SourceGitHub, model.KindMerge, env, commit, normalize.Facts{Repo: "acme/shop-frontend"}, `{"image_bumps":[{"file":"`+env+`/kustomization.yaml","old":"`+from+`","new":"`+to+`"}]}`)
		event(model.SourceFlux, model.KindDeploy, env, commit, normalize.Facts{ObjectName: "shop"}, "")
	}
	get := func(path string, into any) {
		t.Helper()
		_, body := doRequest(t, http.MethodGet, ts.URL+path, testToken, nil)
		if err := json.Unmarshal(body, into); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
	}
	aliases := func() []store.Alias {
		t.Helper()
		var r store.DoctorReport
		get("/api/v1/doctor", &r)
		return r.Aliases
	}
	basis := func() string {
		t.Helper()
		var d query.DiffReport
		get("/api/v1/diff?a=staging&b=prod", &d)
		if len(d.Rows) != 1 || d.Rows[0].Service != "shop" {
			t.Fatalf("%+v", d.Rows)
		}
		return d.Rows[0].Basis
	}

	promote("staging", "ccc1111", "11-aaa0000", "12-aaa1111")
	promote("prod", "ccc2222", "11-aaa0000", "12-aaa1111")
	want := store.Alias{Service: "shop", Called: "shop-frontend", Repo: "acme/shop-frontend", Source: "github"}
	if got := aliases(); !reflect.DeepEqual(got, []store.Alias{want}) {
		t.Fatalf("%+v", got)
	}
	if b := basis(); b != query.BasisManifests {
		t.Errorf("compared by %s", b)
	}

	body, err := json.Marshal(map[string]any{"rules": append([]normalize.Rule{
		{Match: normalize.RuleMatch{Source: want.Source, Repo: want.Repo}, Set: normalize.RuleSet{Service: want.Service}},
	}, rules...)})
	if err != nil {
		t.Fatal(err)
	}
	if resp, rbody := doRequest(t, http.MethodPut, ts.URL+"/api/v1/config/rules", testToken, body); resp.StatusCode >= 300 {
		t.Fatalf("%d %s", resp.StatusCode, rbody)
	}
	if got := aliases(); len(got) != 0 {
		t.Errorf("with the rule: %+v", got)
	}
	promote("staging", "ccc3333", "12-aaa1111", "13-bbb1111")
	promote("prod", "ccc4444", "12-aaa1111", "13-bbb1111")
	if b := basis(); b != query.BasisImage {
		t.Errorf("compared by %s", b)
	}
}
