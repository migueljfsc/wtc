package main

import (
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/query"
)

func TestPrintOverdue(t *testing.T) {
	var out strings.Builder
	if err := printOverdue(&out, &query.OverdueReport{Items: []query.OverdueItem{
		{Check: query.CheckNotFetched, Subject: "api", What: "GitRepository shop/api", Detail: "failing for 3 h", Reason: "no such\n  host " + strings.Repeat("x", 300)},
		{Check: query.CheckNotFetched, Subject: "web", What: "HelmChart shop/web", Detail: "failing for 1 h"},
		{Check: query.CheckStopped, Subject: "web", What: "Kustomization shop/web", Detail: "last heard of 3 h ago", Note: "it may be suspended"},
	}}); err != nil {
		t.Fatal(err)
	}
	const want = `Can't be fetched
  api  GitRepository shop/api  failing for 3 h
                               no such host xxx`
	const then = `x…
  web  HelmChart shop/web      failing for 1 h
Stopped reconciling
  web  Kustomization shop/web  last heard of 3 h ago
                               it may be suspended
`
	if got := out.String(); !strings.HasPrefix(got, want) || !strings.HasSuffix(got, then) || strings.Count(got, "x") > 200 {
		t.Errorf("got\n%s", got)
	}
}
