package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/store"
)

func TestDoctorOutput(t *testing.T) {
	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	oldest := now.Add(-23 * time.Minute)
	var out bytes.Buffer
	printDoctor(&out, &store.DoctorReport{
		TotalEvents: 3, OldestEvent: &oldest,
		Sources: []store.SourceHealth{{Source: "generic", Count24h: 3, LastTS: now.Add(-2 * time.Minute)}},
		Waiting: []string{"github", "flux"}, WaitingClusters: []string{"prod-us"},
		PollFailures: []store.PollFailure{{
			Source: "github", Since: now.Add(-3 * time.Minute), Repos: []string{"acme/api", "acme/web", "acme/x"},
			LastError: "github api /repos/acme/api/actions/runs: HTTP 401: Bad credentials",
		}},
		Refused:    []store.SourceError{{Source: "flux", Count: 4, LastError: "invalid flux signature", LastAt: now.Add(-time.Minute)}},
		Incomplete: []store.SourceError{{Source: "argocd", Count: 2, LastError: "old template", LastAt: now.Add(-time.Minute)}},
		Unheard: []store.Unheard{
			{Cluster: "prod", Kind: "HelmRelease", Namespace: "shop", Objects: []string{"api", "cart", "web", "zoo"}, Since: now.Add(-2 * time.Hour)},
			{Kind: "Kustomization", Namespace: "2048", Objects: []string{"web"}, Since: now.Add(-3 * time.Hour)},
		},
		Conflicts: []store.Conflict{{Env: "dev", Cluster: "dev", Service: "web", Objects: []string{"HelmRelease feat-12-cart/web", "HelmRelease shop/web"}}},
		Poll:      []store.PollState{{Repo: "acme/api", Resource: "runs"}, {Repo: "acme/api", Resource: "prs"}, {Repo: "acme/web", Resource: "runs"}},
		Aliases:   []store.Alias{{Service: "2048", Called: "game-2048", Repo: "acme/game-2048", Source: "github"}},
	}, now)
	got := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{
		"oldest 23 min ago",
		"generic 2 min ago 3",
		"github nothing yet 0 flux nothing yet 0 cluster prod-us nothing yet 0",
		"github: failing for 3 min (acme/api and 2 more) · github api /repos/acme/api/actions/runs: HTTP 401: Bad credentials",
		"flux: 4, the last 1 min ago · invalid flux signature",
		"argocd: 2, the last 1 min ago · old template",
		"cluster prod: api, cart, web +1, changed 2 h ago - { kind: HelmRelease, name: '*', namespace: shop }",
		"no cluster name: web, changed 3 h ago - { kind: Kustomization, name: '*', namespace: \"2048\" }",
		"repos polled: 2 (",
		"web in dev: HelmRelease feat-12-cart/web, HelmRelease shop/web",
		`2048 is game-2048 in acme/game-2048 - { match: { source: "github", repo: "acme/game-2048" }, set: { service: "2048" } }`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}

	out.Reset()
	printDoctor(&out, &store.DoctorReport{}, now)
	if s := out.String(); strings.Contains(s, "poll") || strings.Contains(s, "refused") || strings.Contains(s, "Alert") || strings.Contains(s, "namespaces") || strings.Contains(s, "names") {
		t.Errorf("trouble without any:\n%s", s)
	}
}
