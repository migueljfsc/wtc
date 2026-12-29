package main

import (
	"os"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/store"
)

func TestActor(t *testing.T) {
	// Whoever runs the tests, and wherever.
	for _, name := range []string{"CI", "GITLAB_CI", "GITHUB_EVENT_NAME", "GITHUB_TRIGGERING_ACTOR"} {
		t.Setenv(name, "")
	}
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_ACTOR", "alice")
	t.Setenv("WTC_ACTOR", "") // restores it afterwards

	run, st := cliWithStore(t)
	for _, tt := range []struct {
		args string
		env  string // "-" when it isn't set
		want string
	}{
		{"wrap -- true", "-", "alice"},
		{"wrap -- true", "bob", "bob"},
		{"wrap -- true", "", ""},
		{"wrap --actor carol -- true", "bob", "carol"},
		{"wrap --actor= -- true", "bob", ""},
		{"record --kind manual --title t", "-", ""},
		{"record --kind manual --title t", "bob", "bob"},
		{"record --kind manual --title t --actor carol", "bob", "carol"},
		{"gone --service api --yes", "-", ""},
		{"gone --service api --yes", "bob", "bob"},
	} {
		if strings.HasPrefix(tt.args, "gone") {
			if out, err := run("record", "--kind", "deploy", "--status", "succeeded", "--env", "prod", "--service", "api", "--title", "d"); err != nil {
				t.Fatal(err, out)
			}
		}
		if err := os.Setenv("WTC_ACTOR", tt.env); err != nil {
			t.Fatal(err)
		}
		if tt.env == "-" {
			if err := os.Unsetenv("WTC_ACTOR"); err != nil {
				t.Fatal(err)
			}
		}
		if out, err := run(strings.Fields(tt.args)...); err != nil {
			t.Fatalf("wtc %s: %v\n%s", tt.args, err, out)
		}
		events, _, err := st.ListEvents(t.Context(), store.Filter{Limit: 1})
		if err != nil || len(events) != 1 || events[0].Actor != tt.want {
			t.Errorf("wtc %s with WTC_ACTOR %q: %+v, %v, want %q", tt.args, tt.env, events, err, tt.want)
		}
	}
}
