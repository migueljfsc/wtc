package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/server"
	"github.com/migueljfsc/wtc/internal/store"
)

// cli runs wtc commands against a server of its own.
func cli(t *testing.T) func(args ...string) (string, error) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "wtc.db"))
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
		{"log"}, {"where", "4f2a91c"}, {"diff", "staging", "prod"}, {"around", id}, {"blast", id},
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

func TestExportAndBackupFiles(t *testing.T) {
	run := cli(t)
	if out, err := run("record", "--kind", "manual", "--title", "hello"); err != nil {
		t.Fatalf("record: %v\n%s", err, out)
	}
	dir := t.TempDir()
	csv, db := filepath.Join(dir, "out.csv"), filepath.Join(dir, "out.db")
	if out, err := run("export", "--out", csv); err != nil {
		t.Fatalf("export: %v\n%s", err, out)
	}
	if data, err := os.ReadFile(csv); err != nil || strings.Count(string(data), "\n") != 2 { //nolint:gosec // test path
		t.Errorf("export = %q (%v), want a header and one row", data, err)
	}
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
