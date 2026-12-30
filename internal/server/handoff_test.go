package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/config"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// aShift has a deploy to prod that failed, an alert that fires there, and one to staging.
func aShift(t *testing.T, url string) {
	t.Helper()
	ago := func(d time.Duration) string { return model.FormatTS(time.Now().Add(-d)) }
	for _, body := range []string{
		`{"kind":"deploy","source":"helm","env":"prod","service":"api","status":"failed","ts":"` + ago(2*time.Hour) + `",
		  "title":"helm upgrade api ./chart","artifact":"ghcr.io/acme/api:1.4.0","details":{"message":"no route to db-1.internal"},"dedup_key":"shift:1"}`,
		`{"kind":"alert","env":"prod","service":"web","cluster":"prod-eu","status":"started","ts":"` + ago(time.Hour) + `","title":"HighErrorRate: many","dedup_key":"shift:2"}`,
		`{"kind":"deploy","source":"helm","env":"staging","service":"web","status":"succeeded","ts":"` + ago(3*time.Hour) + `",
		  "title":"helm upgrade web ./chart","artifact":"ghcr.io/acme/web:1.5.0","dedup_key":"shift:3"}`,
	} {
		if resp, data := doRequest(t, http.MethodPost, url+"/ingest/generic", testToken, []byte(body)); resp.StatusCode != http.StatusCreated {
			t.Fatalf("ingest = %d %s", resp.StatusCode, data)
		}
	}
}

func TestHandoffOverHTTP(t *testing.T) {
	ts := newTestServer(t)
	aShift(t, ts.URL)
	for params, want := range map[string][4]int{ // alerts, failures, envs, services listed in the first one
		"":                 {1, 1, 2, 0},
		"?env=staging":     {0, 0, 1, 1},
		"?service=api":     {0, 1, 1, 0},
		"?cluster=prod-eu": {1, 0, 0, 0},
		"?since=" + time.Now().Add(-90*time.Minute).UTC().Format(time.RFC3339): {1, 1, 0, 0},
	} {
		resp, body := doRequest(t, http.MethodGet, ts.URL+"/api/v1/handoff"+params, testToken, nil)
		var r query.HandoffReport
		if err := json.Unmarshal(body, &r); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d, %v", params, resp.StatusCode, err)
		}
		got := [4]int{len(r.Alerts), len(r.Failures), len(r.Envs)}
		if len(r.Envs) > 0 {
			got[3] = len(r.Envs[0].Changed)
		}
		if got != want {
			t.Errorf("%q: got %v, want %v in\n%s", params, got, want, body)
		}
		if strings.Contains(string(body), ":null") {
			t.Errorf("%q has a null in it:\n%s", params, body)
		}
	}
}

// The report goes by what the config says of environments and migrations.
func TestHandoffKnowsTheConfig(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	files, err := normalize.NewMigrationFiles([]string{"schema/*.ddl"})
	if err != nil {
		t.Fatal(err)
	}
	s := New(st, Options{
		Tokens: []string{testToken}, Previews: model.Previews{"try-*"}, MigrationFiles: files,
		ConfigView: config.View{EnvOrder: []string{"lab", "shop"}},
	}, slog.New(slog.DiscardHandler))
	put := func(ago time.Duration, kind model.Kind, env, sha, payload string) {
		t.Helper()
		e := &model.Event{
			ID: model.NewID(), TS: time.Now().Add(-ago), IngestedAt: time.Now(), Source: model.SourceGitHub, Kind: kind, Status: model.StatusSucceeded,
			Env: env, Service: "api", Repo: "acme/api", Ref: strings.Repeat(sha, 40), Title: "PR #" + sha + " merged: Change", DedupKey: string(kind) + env + sha, Payload: payload,
		}
		if kind == model.KindDeploy {
			e.Artifact = "acme/api:sha-" + strings.Repeat(sha, 7)
		} else {
			e.Facts = `{"facts":{"paths":["schema/7_orders.ddl"]}}`
		}
		if _, _, err := st.Ingest(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	put(50*time.Hour, model.KindMerge, "", "1", "")
	put(49*time.Hour, model.KindDeploy, "shop", "1", "")
	put(30*time.Hour, model.KindMerge, "", "2", "")
	for _, env := range []string{"shop", "lab", "try-1"} {
		put(time.Hour, model.KindDeploy, env, "2", "")
	}
	r, err := s.Handoff(t.Context(), time.Now().Add(-8*time.Hour), store.AggScope{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Envs) != 2 || r.Envs[0].Env != "shop" || r.Envs[1].Changed != nil || r.Previews.Total != 1 {
		t.Fatalf("%+v", r)
	}
	if c := r.Envs[0].Changed; len(c) != 1 || c[0].WithMigrations != 1 {
		t.Errorf("changed: %+v", c)
	}
}

func TestDigest(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := New(st, Options{Tokens: []string{testToken}}, slog.New(slog.DiscardHandler))
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	aShift(t, ts.URL)
	said := make(chan string, 1)
	slack := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var m struct{ Text string }
		_ = json.Unmarshal(body, &m)
		said <- m.Text
	}))
	t.Cleanup(slack.Close)
	for _, omit := range []bool{false, true} {
		d := NewDigestScheduler(s.Handoff, Digest{Webhook: slack.URL, Interval: time.Minute, Window: 24 * time.Hour, OmitReason: omit}, slog.New(slog.DiscardHandler))
		d.post(t.Context())
		select {
		case text := <-said:
			if !strings.Contains(text, "*Needs a look*\n• [prod] HighErrorRate: many, *firing for 60 min*") || strings.Contains(text, "db-1.internal") == omit || !strings.Contains(text, "staging 1") {
				t.Errorf("omit the reason: %v\n%s", omit, text)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was posted")
		}
	}
	if NewDigestScheduler(s.Handoff, Digest{Webhook: slack.URL}, nil) != nil || NewDigestScheduler(s.Handoff, Digest{Interval: time.Hour}, nil) != nil {
		t.Error("it needs an interval and a webhook")
	}
}
