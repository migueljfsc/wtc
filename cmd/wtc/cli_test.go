package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/server"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// cli runs wtc commands against a server of its own.
func cli(t *testing.T) func(args ...string) (string, error) {
	t.Helper()
	run, _ := cliWithStore(t)
	return run
}

// cliWithStore also gives the server's store, for events no command can record.
func cliWithStore(t *testing.T) (func(args ...string) (string, error), *store.Store) {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(server.New(st, server.Options{Tokens: []string{"t"}}, slog.New(slog.DiscardHandler)).Handler())
	t.Cleanup(func() { ts.Close(); _ = st.Close() })
	return func(args ...string) (string, error) {
		var out bytes.Buffer
		root := newRootCmd()
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(append([]string{"--server", ts.URL, "--token", "t"}, args...))
		err := root.Execute()
		return out.String(), err
	}, st
}

// A pull request that changes staging and prod is an answer to "what changed in prod?".
func TestLogShowsEveryPlace(t *testing.T) {
	run, st := cliWithStore(t)
	at := time.Now().UTC().Add(-time.Minute)
	ev := &model.Event{
		ID: model.NewID(), TS: at, IngestedAt: at, Source: model.SourceGitHub, Kind: model.KindMerge,
		Status: model.StatusSucceeded, Env: "staging", Service: "api", Title: "PR #7 merged: bump", DedupKey: "pr:7",
		Places: []model.Place{{Env: "staging", Service: "api"}, {Env: "prod", Service: "web"}},
	}
	if _, _, err := st.Ingest(t.Context(), ev); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		"log --env prod":                 "staging, prod",
		"log --service web":              "api, web",
		"show " + ev.ID:                  "api, web in staging, prod",
		"export --env prod --format csv": `""env"":""prod""`,
		"log --env prod --json":          `"places"`,
	} {
		if out, err := run(strings.Fields(args)...); err != nil || !strings.Contains(out, want) {
			t.Errorf("wtc %s: %v, want %q in\n%s", args, err, want, out)
		}
	}
	if out, err := run("log", "--env", "prod", "--service", "api"); err != nil || strings.Contains(out, "PR #7") {
		t.Errorf("api didn't change in prod: %v\n%s", err, out)
	}
}

// Every command that reads, as text and as JSON.
func TestReadCommands(t *testing.T) {
	run := cli(t)
	if out, err := run("record", "--kind", "deploy", "--status", "succeeded", "--env", "prod", "--service", "api",
		"--ref", "4f2a91c", "--title", "deploy api"); err != nil {
		t.Fatalf("record: %v\n%s", err, out)
	}
	var log struct {
		Events []struct {
			ID string `json:"id"`
		} `json:"events"`
	}
	out, err := run("log", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(out), &log); err != nil || len(log.Events) != 1 {
		t.Fatalf("log --json = %s (%v), want one event", out, err)
	}
	id := log.Events[0].ID

	for _, args := range [][]string{
		{"log"}, {"where", "4f2a91c"}, {"diff", "staging", "prod"}, {"blast", id},
		{"changes"}, {"dora"}, {"handoff"}, {"doctor"}, {"config"}, {"explain", id},
	} {
		if out, err := run(args...); err != nil || out == "" {
			t.Errorf("wtc %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		out, err := run(append(args, "--json")...)
		if err != nil || !json.Valid([]byte(out)) {
			t.Errorf("wtc %s --json: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

func TestExportFile(t *testing.T) {
	run := cli(t)
	if out, err := run("record", "--kind", "manual", "--title", "hello"); err != nil {
		t.Fatalf("record: %v\n%s", err, out)
	}
	csv := filepath.Join(t.TempDir(), "out.csv")
	if out, err := run("export", "--out", csv); err != nil {
		t.Fatalf("export: %v\n%s", err, out)
	}
	if data, err := os.ReadFile(csv); err != nil || strings.Count(string(data), "\n") != 2 { //nolint:gosec // test path
		t.Errorf("export = %q (%v), want a header and one row", data, err)
	}
}

func TestBackupFile(t *testing.T) {
	testdb.NeedsSQLite(t)
	run := cli(t)
	db := filepath.Join(t.TempDir(), "out.db")
	if out, err := run("backup", db); err != nil {
		t.Fatalf("backup: %v\n%s", err, out)
	}
	restored, err := store.Open(db)
	if err != nil {
		t.Fatalf("open the backup: %v", err)
	}
	_ = restored.Close()
}

func TestEmptyWindowIsRefused(t *testing.T) {
	run := cli(t)
	for _, cmd := range []string{"log", "changes", "dora"} {
		if _, err := run(cmd, "--since", "1h", "--until", "2h"); err == nil || !strings.Contains(err.Error(), "empty window") {
			t.Errorf("wtc %s with until before since: %v, want an error", cmd, err)
		}
	}
}

func TestChangesSayWhereTheyStand(t *testing.T) {
	run := cli(t)
	record := func(kind, status, env, ref, ts string) {
		t.Helper()
		if out, err := run("record", "--kind", kind, "--status", status, "--env", env, "--service", "api", "--ref", ref, "--artifact", "acme/api:sha-"+ref, "--title", kind, "--ts", ts); err != nil {
			t.Fatalf("record: %v\n%s", err, out)
		}
	}
	record("deploy", "failed", "staging", "a111111", "2026-07-14T10:00:00Z")
	record("deploy", "succeeded", "staging", "a111111", "2026-07-14T10:10:00Z")
	record("deploy", "succeeded", "staging", "b222222", "2026-07-14T10:00:00Z")
	record("deploy", "failed", "prod", "b222222", "2026-07-14T10:10:00Z")
	record("build", "failed", "", "c333333", "2026-07-14T10:00:00Z")
	record("build", "succeeded", "", "d444444", "2026-07-14T10:00:00Z")
	record("deploy", "started", "dev", "e555555", "2026-07-14T10:00:00Z")
	out, err := run("changes", "--since", "2026-07-14")
	if err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string]string{
		"a111111": " deployed ", "b222222": " failed in prod ", "c333333": " build failed ", "d444444": " in progress ", "e555555": " in progress ",
	} {
		_, rest, _ := strings.Cut(out, ref)
		line, _, _ := strings.Cut(rest, "\n")
		if !strings.Contains(line, want) {
			t.Errorf("%s: %q, want%q", ref, line, want)
		}
	}
}

func TestShowSaysWhyADeployFailed(t *testing.T) {
	run := cli(t)
	record := func(args ...string) string {
		t.Helper()
		out, err := run(append([]string{"record", "--service", "api"}, args...)...)
		if err != nil {
			t.Fatalf("record: %v\n%s", err, out)
		}
		return strings.Fields(out)[1]
	}
	deploy := func(sha, status, ts string, more ...string) string {
		return record(append([]string{"--kind", "deploy", "--env", "prod", "--title", "deploy " + sha, "--artifact", "acme/api:sha-" + sha, "--status", status, "--ts", ts}, more...)...)
	}
	deploy("aaaaaaa", "succeeded", "2026-07-14T10:00:00Z")
	id := deploy("bbbbbbb", "failed", "2026-07-15T10:00:00Z", "--reason", "timed out\npassword=hunter2", "--url", "https://ci.acme.dev/7")

	out, err := run("show", id)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"deploy bbbbbbb\n", "failed deploy", "api sha-bbbbbbb in prod", "https://ci.acme.dev/7", id,
		"\nWhy it failed\n  timed out\n  password=[REDACTED]\n",
		"\nLast one that worked: sha-aaaaaaa, 24 h before\n", "\nNo deploy has worked there since.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}

	fixed := deploy("bbbbbbb", "succeeded", "2026-07-15T11:00:00Z")
	if out, _ = run("show", id); !strings.Contains(out, "\nWorked again: sha-bbbbbbb, 60 min after\n") {
		t.Errorf("not told that it works now:\n%s", out)
	}
	if out, _ = run("show", fixed); strings.Contains(out, "Why") || strings.Contains(out, "since") || !strings.Contains(out, "\nBefore it: sha-aaaaaaa, 25 h earlier\n") {
		t.Errorf("a deploy that worked:\n%s", out)
	}
	if out, err = run("show", id, "--json"); err != nil || !json.Valid([]byte(out)) || !strings.Contains(out, `"reason"`) {
		t.Errorf("json: %v\n%s", err, out)
	}
	if _, err = run("show", "01NOPE"); err == nil || !strings.Contains(err.Error(), "no event with id") {
		t.Errorf("unknown id: %v", err)
	}
}

func TestPendingMarksMigrations(t *testing.T) {
	r := &query.PendingReport{From: "staging", To: "prod", Services: []query.PendingService{{
		Service: "api", Current: "v1", Next: "v2", Total: 2, WithMigrations: 1, FilesUnknown: 1, Complete: true,
		Changes: []query.PendingChange{{Number: "#12", Title: "orders", Actor: "bob", Migrations: []string{"0002_orders"}}, {Number: "#9", Title: "users"}},
	}}}
	var out strings.Builder
	if err := printPending(&out, r); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"2 changes in 1 service, 1 with a migration\n",
		"  #12  orders (migration 0002_orders)  bob\n  #9   users                           -\n",
		"\n\nThe files of 1 change aren't known, so migrations in them aren't marked.\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}

func TestShowListsWhatADeployBrought(t *testing.T) {
	r := &query.EventReport{
		Event:    model.Event{Title: "deploy", Kind: model.KindDeploy, Status: model.StatusSucceeded, Env: "prod", Service: "api"},
		Previous: &model.Event{},
		Brought: &query.PendingService{
			Service: "api", Current: "v1", Next: "v3", Total: 5, CompareURL: "https://git.acme.dev/compare",
			Changes: []query.PendingChange{{Number: "#12", Title: "add retries", Actor: "bob", Migrations: []string{"3_a", "4_b"}}, {Number: "#9", Title: "shared code", Unsure: true}},
			Notes:   []string{"some note"},
		},
	}
	show := func() string {
		var out strings.Builder
		if err := printEvent(&out, r); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	r.Event.Deployed = &model.Deployed{Version: "v3"}
	if out := show(); !strings.Contains(out, "succeeded deploy · api v3 in prod · ") {
		t.Errorf("no version:\n%s", out)
	}
	want := "\nNew in it\n  #12  add retries (2 migrations, 3_a to 4_b)  bob\n  #9   shared code (may not affect api)        -\n  and 3 more\n  https://git.acme.dev/compare\n\nSome note.\n"
	if out := show(); !strings.HasSuffix(out, want) {
		t.Errorf("got\n%s", out)
	}
	r.Event.Source, r.Event.Artifact, r.Event.Ref = model.SourceFlux, "api@2.0.0", "abc1234"
	if out := show(); !strings.Contains(out, "\n  api@2.0.0, commit abc1234\n") {
		t.Errorf("a Helm release:\n%s", out)
	}
	r.Event.Artifact, r.Event.Ref = "api@2.0.0+448665d2d977", "448665d2d977"
	if out := show(); !strings.Contains(out, "\n  api@2.0.0+448665d2d977\n") {
		t.Errorf("a chart from git:\n%s", out)
	}
	r.Changed = []string{"Deployment/shop/api configured", "Service/shop/old deleted"}
	if out := show(); !strings.Contains(out, "\nChanged there\n  Deployment/shop/api configured\n  Service/shop/old deleted\n\nBefore it") {
		t.Errorf("objects:\n%s", out)
	}
	r.Brought.Back = true
	if out := show(); !strings.Contains(out, "Taken out, because") || strings.Contains(out, "New in it") {
		t.Errorf("going back:\n%s", out)
	}
}

// Rules in git are tried on the stored events before they are merged.
func TestConfigCheck(t *testing.T) {
	run, st := cliWithStore(t)
	at := time.Now().UTC().Add(-time.Minute)
	for i, repo := range []string{"acme/shop-frontend", "acme/shop-frontend", "acme/api"} {
		ev := &model.Event{
			ID: model.NewID(), TS: at, IngestedAt: at, Source: model.SourceGitHub, Kind: model.KindBuild,
			Status: model.StatusSucceeded, Title: "CI #" + strconv.Itoa(i), DedupKey: strconv.Itoa(i),
		}
		engine, err := normalize.NewEngine([]normalize.Rule{{Set: normalize.RuleSet{Service: `{{ trimPrefix .Repo "acme/" }}`}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.Apply(ev, normalize.Facts{Source: "github", Repo: repo}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "values.yaml")
	check := func(rules string, args ...string) string {
		t.Helper()
		if err := os.WriteFile(file, []byte("config:\n  rules:\n"+rules), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := run(append([]string{"config", "check", file}, args...)...)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return strings.Join(strings.Fields(out), " ")
	}
	const byRepo = "    - set: { service: '{{ trimPrefix .Repo \"acme/\" }}' }\n"
	const alias = "    - { match: { repo: acme/shop-frontend }, set: { service: shop } }\n"
	if got := check(byRepo); got != "These rules would change none of the 3 stored events that rules can say something about." {
		t.Error(got)
	}
	got := check(alias + byRepo)
	for _, want := range []string{"These rules would change 2 of the 3 stored events", "EVENTS FIELD NOW THEN FOR EXAMPLE", "2 service shop-frontend shop CI #0"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
	if strings.Contains(got, "portal") {
		t.Error(got)
	}
	if got := check(alias+byRepo, "--json"); !strings.Contains(got, `"changed": 2`) {
		t.Error(got)
	}

	// Rules that were saved in the portal go before the file's.
	if err := st.SetConfigOverride(t.Context(), "rules", "[]"); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(server.New(st, server.Options{Tokens: []string{"t"}}, slog.New(slog.DiscardHandler)).Handler())
	t.Cleanup(ts.Close)
	if got := check(alias, "--server", ts.URL); !strings.Contains(got, "saved in the portal") {
		t.Error(got)
	}
}

func TestShowNamesTheCauseOfAnAlert(t *testing.T) {
	report := query.EventReport{
		Event: model.Event{ID: "01ALERT", Title: "HighErrorRate", Kind: model.KindAlert, Status: model.StatusStarted, Env: "prod", Service: "api"},
		Cause: &query.Cause{
			Event: &model.Event{
				ID: "01DEPLOY", Kind: model.KindDeploy, Service: "api", Title: "Deployment api configured",
				Deployed: &model.Deployed{Version: "102-3daa59b", Number: "#4", Title: "Cache prices", Author: "bob"},
			},
			Reasons: []string{"41s before", "same env (prod)"}, Brought: 3, Others: 2, WindowMS: (2 * time.Hour).Milliseconds(),
			LastQuiet: &query.QuietVersion{Version: "101-08f50e5", RanMS: time.Hour.Milliseconds()},
		},
	}
	show := func() string {
		var out strings.Builder
		if err := printEvent(&out, &report); err != nil {
			t.Fatal(err)
		}
		_, about, _ := strings.Cut(out.String(), "\n\n")
		return about
	}
	want := `Likely cause
  deploy api 102-3daa59b: Cache prices (#4 by bob) and 2 more
  41s before · same env (prod)
  01DEPLOY

2 other changes would fit, see: wtc blast 01ALERT

Last version without alerts: 101-08f50e5, ran 60 min
`
	if got := show(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	report.Cause = &query.Cause{WindowMS: (2 * time.Hour).Milliseconds()}
	if got := show(); got != "No change to prod in the 2 h before.\n" {
		t.Error(got)
	}
	report.Event.Env = ""
	if got := show(); got != "No change to api in the 2 h before.\n" {
		t.Error(got)
	}
}

func TestShowSaysHowOftenItWasTried(t *testing.T) {
	last := time.Date(2026, 7, 15, 11, 30, 0, 0, time.UTC)
	report := query.EventReport{
		Event:  model.Event{Title: "HelmRelease shop/api: UpgradeFailed, 7 times", Kind: model.KindDeploy, Status: model.StatusFailed, TS: last.Add(-time.Hour)},
		Reason: "timeout", Attempts: 7, LastAttempt: &last,
	}
	show := func() string {
		var out strings.Builder
		if err := printEvent(&out, &report); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if want := "\nWhy it failed\n  timeout\n\nTried 7 times, the last at " + localTime(last) + "\n"; !strings.HasSuffix(show(), want) {
		t.Errorf("%s\nwant %s", show(), want)
	}
	report.LastReason = "no such secret:\ndb"
	if want := "the last at " + localTime(last) + ", when it failed because\n  no such secret:\n  db\n"; !strings.HasSuffix(show(), want) {
		t.Errorf("%s\nwant %s", show(), want)
	}
	report.Event.Status, report.LastReason = model.StatusSucceeded, ""
	if want := "\nDone 7 times, the last at " + localTime(last) + "\n"; !strings.HasSuffix(show(), want) {
		t.Errorf("%s\nwant %s", show(), want)
	}
}

// The merge of a promotion and its deploy are one line, and --json has both.
func TestLogJoinsAMergeAndItsDeploy(t *testing.T) {
	run, st := cliWithStore(t)
	at := time.Now().UTC().Add(-time.Hour)
	put := func(ev model.Event) {
		t.Helper()
		ev.ID, ev.IngestedAt, ev.Status, ev.Env, ev.Service, ev.DedupKey = model.NewID(), at, model.StatusSucceeded, "prod", "api", ev.Title
		if _, _, err := st.Ingest(t.Context(), &ev); err != nil {
			t.Fatal(err)
		}
	}
	const sha = "a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0"
	put(model.Event{TS: at, Source: model.SourceGitHub, Kind: model.KindMerge, Actor: "bob", Ref: sha, Title: "PR #7 merged: promote"})
	if out, err := run("log"); err != nil || !strings.Contains(out, "PR #7") {
		t.Fatalf("not deployed yet, so it has a line of its own: %v\n%s", err, out)
	}
	put(model.Event{TS: at.Add(time.Minute), Source: model.SourceFlux, Kind: model.KindDeploy, Ref: sha, Title: "Kustomization prod/api: ReconciliationSucceeded"})
	if out, err := run("log"); err != nil || strings.Contains(out, "PR #7") || !strings.Contains(out, "bob") {
		t.Errorf("want one line that names bob: %v\n%s", err, out)
	}
	if out, err := run("log", "--json"); err != nil || !strings.Contains(out, "PR #7") || !strings.Contains(out, `"deploys"`) {
		t.Errorf("want both events: %v\n%s", err, out)
	}
	if out, err := run("log", "--kind", "merge"); err != nil || !strings.Contains(out, "PR #7") {
		t.Errorf("asked for merges: %v\n%s", err, out)
	}
}
