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
