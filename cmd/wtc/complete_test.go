package main

import (
	"slices"
	"strings"
	"testing"
)

func TestCompletion(t *testing.T) {
	run := seeded(t)
	// What the shell gets for a line, and whether it may add file names.
	complete := func(line ...string) ([]string, bool) {
		t.Helper()
		out, err := run(append([]string{"__complete"}, line...)...)
		if err != nil {
			t.Fatalf("%q: %v\n%s", line, err, out)
		}
		names, rest, ok := strings.Cut(out, ":")
		if !ok {
			t.Fatalf("%q: no directive in %q", line, out)
		}
		return strings.Fields(names), strings.HasPrefix(rest, "0")
	}
	for _, c := range []struct {
		line string // what comes after the last space is being completed
		want string
	}{
		{"log --env ", "prod staging"},
		{"log --env pr", "prod"},
		{"log --env PR", "prod"},
		{"log --env prod,", "prod,staging"},
		{"log --env prod,s", "prod,staging"},
		{"log --actor ", "alice bob"},
		{"log --source ", "manual"},
		{"log --kind de", "deploy"},
		{"log --status s", "started succeeded"},
		{"log --since y", "yesterday"},
		{"export --format ", "csv json ndjson"},
		{"diff ", "prod staging"},
		{"diff staging ", "prod"},
		{"diff staging prod ", ""},
		{"pending staging ", "prod"},
		{"pending staging prod --service ch", "checkout"},
		{"blast --env ", "prod staging"},
		{"record --service ", "checkout"},
		{"wrap --env st", "staging"},
		{"wrap --kind sch", "schema_change"},
		{"log --query ", ""},
		{"log ", ""},
	} {
		got, files := complete(strings.Split(c.line, " ")...)
		if want := strings.Fields(c.want); !slices.Equal(got, want) || files {
			t.Errorf("%q: got %q (files %v), want %q without files", c.line, got, files, want)
		}
	}
	for _, line := range []string{"backup ", "serve --config ", "export --out ", "wrap -- helm "} {
		if _, files := complete(strings.Split(line, " ")...); !files {
			t.Errorf("%q must complete file names", line)
		}
	}
}

func TestCompletionIsQuietWithoutAServer(t *testing.T) {
	run := cli(t)
	out, err := run("__complete", "--server", "http://127.0.0.1:1", "log", "--env", "")
	if err != nil || !strings.HasPrefix(out, ":4\n") {
		t.Errorf("err %v, got %q; want nothing offered", err, out)
	}
}

func TestCompletionOfEventIDs(t *testing.T) {
	run := seeded(t) // two deploys, checkout by alice and by bob
	for _, a := range [][]string{
		{"--title", "HighErrorRate firing", "--env", "prod", "--ts", "2026-07-14T10:00:00Z"},
		{"--title", "DiskFull\tfiring", "--ts", "2026-07-14T11:00:00Z"},
	} {
		if out, err := run(append([]string{"record", "--kind", "alert", "--status", "started"}, a...)...); err != nil {
			t.Fatalf("record: %v\n%s", err, out)
		}
	}
	offered := func(command, typed string) (ids, about []string) {
		t.Helper()
		out, err := run("__complete", command, typed)
		if err != nil {
			t.Fatalf("%s: %v\n%s", command, err, out)
		}
		for line := range strings.Lines(out) {
			if id, text, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
				ids, about = append(ids, id), append(about, text)
			}
		}
		if !strings.Contains(out, "\n:36\n") && len(ids) > 0 { // no files, keep the order
			t.Errorf("%s: wrong directive in %q", command, out)
		}
		return ids, about
	}
	for _, command := range []string{"blast", "around"} {
		ids, about := offered(command, "")
		if len(ids) != 2 || !strings.HasSuffix(about[0], " DiskFull firing") || !strings.HasSuffix(about[1], " prod HighErrorRate firing") {
			t.Fatalf("%s offers %q %q, want the two alerts, newest first", command, ids, about)
		}
		if got, _ := offered(command, strings.ToLower(ids[1])); !slices.Equal(got, ids[1:]) {
			t.Errorf("%s %s offers %q", command, ids[1], got)
		}
		if out, err := run(command, ids[0]); err != nil {
			t.Errorf("%s doesn't take what it offered: %v\n%s", command, err, out)
		}
	}
	if out, err := run("record", "--kind", "alert", "--status", "succeeded", "--title", "over"); err != nil {
		t.Fatal(err, out)
	}
	ids, about := offered("resolve", "")
	if len(ids) != 2 || !strings.HasSuffix(about[0], " DiskFull firing") {
		t.Errorf("resolve offers %q, want those that fire", about)
	}
	if out, _ := run("__complete", "resolve", ids[0], ""); strings.Contains(out, ids[0]) || !strings.Contains(out, ids[1]) {
		t.Errorf("a second one: %s", out)
	}
	if ids, _ := offered("explain", ""); len(ids) != 5 {
		t.Errorf("explain offers %d events, want all 5", len(ids))
	}
	if ids, _ := offered("blast", "2h"); len(ids) != 0 {
		t.Errorf("blast 2h offers %q", ids)
	}
	if out, err := run("__complete", "blast", "x", ""); err != nil || !strings.HasPrefix(out, ":4\n") {
		t.Errorf("a second argument: %v, %q", err, out)
	}
}
