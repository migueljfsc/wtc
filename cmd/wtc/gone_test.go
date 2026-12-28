package main

import (
	"strings"
	"testing"
)

func TestGone(t *testing.T) {
	run := cli(t)
	must := func(args string, want ...string) string {
		t.Helper()
		out, err := run(strings.Fields(args)...)
		if err != nil {
			t.Fatalf("wtc %s: %v\n%s", args, err, out)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("wtc %s: want %q in\n%s", args, w, out)
			}
		}
		return out
	}
	must("record --kind deploy --status succeeded --env old --cluster eks-1 --service api --artifact acme/api:1.0 --title d")
	must("record --kind deploy --status failed --env old --cluster eks-1 --service web --artifact acme/web:2.0 --title d")
	must("record --kind deploy --status succeeded --env prod --service api --artifact acme/api:1.0 --title d")

	out := must("gone --env old", "environment old is gone", "ENV  CLUSTER  SERVICE  VERSION  STATUS", "old  eks-1    web      2.0      failed", "--yes")
	if strings.Contains(out, "prod") || strings.Contains(out, "recorded 0") {
		t.Errorf("a look says\n%s", out)
	}
	must("diff old prod", "acme/api:1.0")
	must("gone --env old --actor ana --yes", "recorded ", "environment old is gone (2 services)")
	must("log --kind removal", "api, web", "environment old is gone", "ana")
	must("diff old prod", "only in prod")
	must("gone --env old", "Nothing is there, as far as wtc knows")
	must("gone --env old --json", `"items": []`)
	must("gone --env pord", "Nothing is there", `no environment is called "pord"; did you mean prod?`)
	must("gone --service api --yes", "(1 place)")

	for args, want := range map[string]string{
		"gone":           "say what is gone: --env, --cluster or --service",
		"gone old":       "takes no arguments",
		"gone --env ,, ": "say what is gone",
	} {
		if out, err := run(strings.Fields(args)...); err == nil || !strings.Contains(out, want) {
			t.Errorf("wtc %s: %v, want %q in\n%s", args, err, want, out)
		}
	}
}
