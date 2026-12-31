package main

import (
	"strings"
	"testing"
	"time"
)

func seeded(t *testing.T) func(args ...string) (string, error) {
	t.Helper()
	run := cli(t)
	for _, args := range [][]string{
		{"--kind", "deploy", "--env", "prod", "--service", "checkout", "--actor", "alice", "--ref", "4f2a91c", "--title", "deploy checkout"},
		{"--kind", "deploy", "--env", "staging", "--service", "checkout", "--actor", "bob", "--ref", "5f2a91c", "--title", "next checkout"},
	} {
		if out, err := run(append([]string{"record", "--status", "succeeded"}, args...)...); err != nil {
			t.Fatalf("record: %v\n%s", err, out)
		}
	}
	return run
}

func TestMistakesAreExplained(t *testing.T) {
	run := seeded(t)
	for _, c := range []struct {
		args string
		want string // in the error
	}{
		{"log --kind deplpy", `"deplpy" is not a kind; did you mean deploy?`},
		{"log --kind deploy,merg", `"merg" is not a kind; did you mean merge?`},
		{"log --status xyzzy", `"xyzzy" is not a status; use one of degraded, failed, started, succeeded, unknown`},
		{"export --kind deplpy", "did you mean deploy?"},
		{"handoff --since lastweek", `--since: "lastweek" is not a time`},
		{"log --since lastweek", `--since: "lastweek" is not a time; use 2h, 7d, yesterday, 2026-07-01 or 2026-07-01T15:04:05Z`},
		{"export --until soon", `--until: "soon" is not a time`},
		{"diff staging prod --at then", `--at: "then" is not a time`},
		{"blast abc", `"abc" is neither an event id nor a time`},
		{"diff staging", "usage: wtc diff <envA> <envB>"},
		{"log prod", `"wtc log" takes no arguments, but got "prod"`},
	} {
		out, err := run(strings.Fields(c.args)...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("wtc %s: %v\n%s\nwant %q", c.args, err, out, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "2006-01-02") {
			t.Errorf("wtc %s shows Go's time layout: %v", c.args, err)
		}
	}
}

func TestUnknownNamesGetAHint(t *testing.T) {
	run := seeded(t)
	for _, c := range []struct{ args, want string }{
		{"log --env prdo", `no environment is called "prdo"; did you mean prod?`},
		{"log --env Prod", `did you mean prod?`},
		{"log --service checkuot", `no service is called "checkuot"; did you mean checkout?`},
		{"log --actor zoe", `no person is called "zoe"; known are alice, bob`},
		{"changes --env qa", `no environment is called "qa"; known are prod, staging`},
		{"diff staging prdo", `no environment is called "prdo"; did you mean prod?`},
		{"pending stagin prod", `no environment is called "stagin"; did you mean staging?`},
		{"pending staging prdo", `no environment is called "prdo"; did you mean prod?`},
		{"overdue --service chekout", `no service is called "chekout"; did you mean checkout?`},
		{"handoff --env prdo", `no environment is called "prdo"; did you mean prod?`},
	} {
		out, err := run(strings.Fields(c.args)...)
		if err != nil || !strings.Contains(out, c.want) {
			t.Errorf("wtc %s: %v\n%s\nwant %q", c.args, err, out, c.want)
		}
	}
	for _, args := range []string{"log --env prdo --json", "log --env prod", "diff staging prod", "pending staging prod", "handoff --env prod", "handoff --env prdo --json"} {
		if out, err := run(strings.Fields(args)...); err != nil || strings.Contains(out, "is called") {
			t.Errorf("wtc %s: %v, want no hint\n%s", args, err, out)
		}
	}
}

func TestPendingArguments(t *testing.T) {
	run := seeded(t)
	if out, err := run("pending"); err != nil || !strings.HasPrefix(out, "staging to prod: ") {
		t.Errorf("without environments: %v\n%s", err, out)
	}
	if _, err := run("pending", "staging"); err == nil || !strings.Contains(err.Error(), "got 1 of 2 arguments") {
		t.Errorf("with one: %v", err)
	}
	if _, err := cli(t)("pending"); err == nil || !strings.Contains(err.Error(), "wtc pending staging prod") {
		t.Errorf("in an empty ledger: %v", err)
	}
}

func TestEmptyLedgerSaysWhatToDo(t *testing.T) {
	run := cli(t)
	for _, args := range []string{"log", "changes", "diff staging prod", "pending staging prod", "handoff"} {
		if out, err := run(strings.Fields(args)...); err != nil || !strings.Contains(out, "wtc demo") {
			t.Errorf("wtc %s: %v\n%s", args, err, out)
		}
	}
}

func TestMissingAndWrongToken(t *testing.T) {
	run := cli(t)
	for token, want := range map[string]string{"": "WTC_API_TOKEN", "nope": "doesn't accept"} {
		if _, err := run("log", "--token="+token); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("token %q: %v, want %q", token, err, want)
		}
	}
}

func TestLogBySourceAndPerson(t *testing.T) {
	run := seeded(t)
	out, err := run("log", "--actor", "alice", "--source", "manual")
	if err != nil || !strings.Contains(out, "deploy checkout") || strings.Contains(out, "next checkout") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestWhereSaysWhenItKnowsNothing(t *testing.T) {
	run := seeded(t)
	for ref, want := range map[string]string{"nosuch": "is no git commit", "abc1234": "nothing is recorded about abc1234"} {
		out, err := run("where", ref)
		if err != nil || !strings.Contains(out, want) || strings.Contains(out, "BUILD") || strings.HasPrefix(out, "\n") {
			t.Errorf("where %s: %v\n%s", ref, err, out)
		}
	}
}

func TestWhatWasRolledBack(t *testing.T) {
	run := cli(t)
	for i, v := range []struct{ kind, sha string }{{"deploy", "aaa1111"}, {"deploy", "bbb2222"}, {"rollback", "aaa1111"}} {
		at := time.Date(2026, 7, 14, 10+i, 0, 0, 0, time.UTC).Format(time.RFC3339)
		if out, err := run("record", "--kind", v.kind, "--env", "prod", "--service", "api", "--artifact", "acme/api:sha-"+v.sha, "--status", "succeeded", "--title", v.kind+" "+v.sha, "--ts", at); err != nil {
			t.Fatalf("record: %v\n%s", err, out)
		}
	}
	for sha, want := range map[string]bool{"aaa1111": false, "bbb2222": true} {
		out, err := run("where", sha)
		if err != nil || strings.Contains(out, "    undone ") != want || strings.Contains(out, "rollback aaa1111") == false {
			t.Errorf("where %s: undone should be %v: %v\n%s", sha, want, err, out)
		}
		out, err = run("changes", "--since", "2026-07-14")
		_, line, _ := strings.Cut(out, sha)
		line, _, _ = strings.Cut(line, "\n")
		if err != nil || strings.Contains(line, "rolled back in prod") != want {
			t.Errorf("changes, %s: %v\n%s", sha, err, out)
		}
	}
}

func TestWhereNothingChanged(t *testing.T) {
	run := seeded(t)
	if _, err := run("record", "--kind", "reconcile", "--env", "prod", "--service", "api", "--ref", "abc9999", "--status", "succeeded", "--title", "x"); err != nil {
		t.Fatal(err)
	}
	if out, err := run("where", "abc9999"); err != nil || out != "prod applied this commit, which changed nothing there\n" {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestParseWhen(t *testing.T) {
	zone := time.FixedZone("here", 2*3600)
	now := time.Date(2026, 7, 14, 15, 30, 0, 0, zone)
	for in, want := range map[string]time.Time{
		"2h":                   now.Add(-2 * time.Hour),
		"today":                time.Date(2026, 7, 14, 0, 0, 0, 0, zone),
		"yesterday":            time.Date(2026, 7, 13, 0, 0, 0, 0, zone),
		"2026-07-01":           time.Date(2026, 7, 1, 0, 0, 0, 0, zone),
		"2026-07-01 09:30":     time.Date(2026, 7, 1, 9, 30, 0, 0, zone),
		"2026-07-01T09:30:00Z": time.Date(2026, 7, 1, 9, 30, 0, 0, time.UTC),
	} {
		if got, err := parseWhen(in, now); err != nil || !got.Equal(want) {
			t.Errorf("parseWhen(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
}

func TestShortList(t *testing.T) {
	for want, in := range map[string][]string{
		"-": nil, "a": {"a"}, "a,b,c": {"a", "b", "c"}, "a,b,+3": {"a", "b", "c", "d", "e"},
	} {
		if got := shortList(in); got != want {
			t.Errorf("shortList(%v) = %q, want %q", in, got, want)
		}
	}
}
