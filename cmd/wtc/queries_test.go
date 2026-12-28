package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/query"
)

func TestDiffOutput(t *testing.T) {
	var out bytes.Buffer
	drift := int64(90 * 24 * 3600)
	err := printDiff(&out, &query.DiffReport{EnvA: "staging", EnvB: "prod", Rows: []query.DiffRow{
		{Service: "api", A: "1.2", B: "1.1", Basis: query.BasisImage, DriftSeconds: &drift},
		{Service: "cart", A: "cart@1.0", B: "cart@1.0", InSync: true, Basis: query.BasisChart},
		{Service: "docs", A: "1.2", B: "1.2", InSync: true, Basis: query.BasisImage},
		{Service: "mail", A: "mail@1.0", B: "mail@1.0", Basis: query.BasisChart, AChart: "1.0", BChart: "1.0"},
		{Service: "news", A: "news@1.0", B: "news@1.1", Basis: query.BasisChart, AChart: "1.0", BChart: "1.1"},
		{Service: "pay", A: "1.2", B: "1.2", Basis: query.BasisImage, AChart: "3.0", BChart: "3.1"},
		{Service: "quiz", A: "1.2", B: "1.1", Basis: query.BasisImage, AChart: "3.0", BChart: "3.0"},
		{Service: "shop", A: "1.2", B: "1.2", Basis: query.BasisImage, BClusters: []query.ClusterVersion{
			{Cluster: "us", Version: "1.2"}, {Cluster: "eu", Version: "1.1"},
		}},
		{Service: "web", A: "abc1234", B: "abc1234", InSync: true, RevisionOnly: true, Basis: query.BasisManifests},
		{Service: "worker", A: "1.2", OnlyIn: "staging", Basis: query.BasisImage},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{
		"api 1.2 1.1 DRIFT 90 days",
		"cart* cart@1.0 cart@1.0 same chart",
		"docs 1.2 1.2 in sync",
		"mail* mail@1.0 mail@1.0 same chart",
		"news* news@1.0 news@1.1 DRIFT",
		"pay 1.2 (chart 3.0) 1.2 (chart 3.1) DRIFT",
		"quiz 1.2 1.1 DRIFT",
		"shop 1.2 1.2 DIFFERS in prod",
		"web* abc1234 abc1234 same commit",
		"worker 1.2 - only in staging",
		"shop in prod: 1.2 on us, 1.1 on eu",
		"* compared by the commit of the manifests or the chart's version, since the images aren't known",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
}

func TestDoraDur(t *testing.T) {
	seconds := func(n float64) *float64 { return &n }
	for want, secs := range map[string]*float64{"-": nil, "12 min": seconds(750), "26 h": seconds(26.5 * 3600), "5 days": seconds(5 * 24 * 3600)} {
		if got := doraDur(secs); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
