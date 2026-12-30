package store

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func kind(k model.Kind) func(*model.Event)     { return func(e *model.Event) { e.Kind = k } }
func fromFlux(e *model.Event)                  { e.Source = model.SourceFlux }
func status(s model.Status) func(*model.Event) { return func(e *model.Event) { e.Status = s } }
func env(v string) func(*model.Event)          { return func(e *model.Event) { e.Env = v } }
func service(v string) func(*model.Event)      { return func(e *model.Event) { e.Service = v } }
func repo(v string) func(*model.Event)         { return func(e *model.Event) { e.Repo = v } }

func TestActivityStats(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	// day0: 2 events (1 succeeded, 1 failed); day1: none; day2: 3 (2 succeeded).
	seed := []struct {
		key string
		ts  time.Time
		st  model.Status
	}{
		{"a:1", base.Add(2 * time.Hour), model.StatusSucceeded},
		{"a:2", base.Add(5 * time.Hour), model.StatusFailed},
		{"a:4", base.Add(48*time.Hour + 2*time.Hour), model.StatusSucceeded},
		{"a:5", base.Add(48*time.Hour + 3*time.Hour), model.StatusUnknown},
	}
	for _, e := range seed {
		if _, _, err := s.Ingest(ctx, testEvent(e.key, e.ts, status(e.st))); err != nil {
			t.Fatalf("ingest %s: %v", e.key, err)
		}
	}

	// Neither what changed nothing counts, nor the commit of a pull request that does.
	commit := func(k model.Kind) func(*model.Event) {
		return func(e *model.Event) { e.Kind, e.Ref, e.Repo = k, "aaa1111aaa1111", "acme/api" }
	}
	for _, e := range []*model.Event{
		testEvent("a:6", base.Add(30*time.Hour), func(e *model.Event) { e.Kind = model.KindReconcile }),
		testEvent("a:3", base.Add(49*time.Hour), status(model.StatusSucceeded), commit(model.KindMerge)),
		testEvent("a:7", base.Add(49*time.Hour), status(model.StatusSucceeded), commit(model.KindPush)),
	} {
		if _, _, err := s.Ingest(ctx, e); err != nil {
			t.Fatalf("ingest %s: %v", e.DedupKey, err)
		}
	}

	got, err := s.ActivityStats(ctx, base, base.Add(72*time.Hour), "day", AggScope{})
	if err != nil {
		t.Fatalf("ActivityStats: %v", err)
	}
	want := []ActivityBucket{
		{TS: "2026-06-01", Total: 2, Succeeded: 1, Failed: 1},
		{TS: "2026-06-02", Total: 0, Succeeded: 0, Failed: 0}, // gap-filled
		{TS: "2026-06-03", Total: 3, Succeeded: 2, Failed: 0},
	}
	if len(got.Buckets) != len(want) {
		t.Fatalf("got %d buckets, want %d: %+v", len(got.Buckets), len(want), got.Buckets)
	}
	for i, w := range want {
		if got.Buckets[i] != w {
			t.Errorf("bucket %d = %+v, want %+v", i, got.Buckets[i], w)
		}
	}
}

func TestActivityStatsHourBucketAndGuards(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	if _, _, err := s.Ingest(ctx, testEvent("h:1", base.Add(90*time.Minute))); err != nil {
		t.Fatal(err)
	}

	got, err := s.ActivityStats(ctx, base, base.Add(3*time.Hour), "hour", AggScope{})
	if err != nil {
		t.Fatalf("hour stats: %v", err)
	}
	if len(got.Buckets) != 3 || got.Buckets[0].TS != "2026-06-01T10:00" {
		t.Fatalf("hour buckets = %+v", got.Buckets)
	}
	if got.Buckets[1].Total != 1 { // the 11:30 event lands in the 11:00 bucket
		t.Errorf("11:00 bucket total = %d, want 1", got.Buckets[1].Total)
	}

	if _, err := s.ActivityStats(ctx, base, base.Add(3*time.Hour), "week", AggScope{}); err == nil {
		t.Error("invalid bucket must error")
	}
	// Oversized: hour buckets over a decade exceeds the cap.
	if _, err := s.ActivityStats(ctx, base, base.AddDate(10, 0, 0), "hour", AggScope{}); err == nil {
		t.Error("oversized window must error")
	}
}

func actor(v string) func(*model.Event) { return func(e *model.Event) { e.Actor = v } }

func TestFacets(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	seed := []*model.Event{
		testEvent("f:1", now, env("prod"), service("api"), repo("acme/api"), actor("alice")),
		testEvent("f:2", now, env("dev"), service("web"), repo("acme/web"), actor("bob")),
		testEvent("f:3", now, env("prod"), service("api"), repo("acme/api"), actor("alice")), // dupes collapse
		testEvent("f:4", now, env(""), service(""), repo(""), actor("")),                     // empties excluded
		testEvent("f:5", now, env("prod"), service("charts"), repo("acme/api"), actor("alice"), kind(model.KindReconcile)),
		testEvent("f:6", now, env("dev"), service("flux-system"), repo("acme/web"), actor("bob"), kind(model.KindPush), fromFlux),
	}
	for _, e := range seed {
		if _, _, err := s.Ingest(ctx, e); err != nil {
			t.Fatalf("ingest %s: %v", e.DedupKey, err)
		}
	}

	f, err := s.Facets(ctx, nil)
	if err != nil {
		t.Fatalf("Facets: %v", err)
	}
	if got := f.Envs; len(got) != 2 || got[0] != "dev" || got[1] != "prod" {
		t.Errorf("envs = %v, want [dev prod]", got)
	}
	if got := f.Services; len(got) != 2 || got[0] != "api" || got[1] != "web" {
		t.Errorf("services = %v, want [api web]", got)
	}
	if got := f.Repos; len(got) != 2 || got[0] != "acme/api" || got[1] != "acme/web" {
		t.Errorf("repos = %v, want [acme/api acme/web]", got)
	}
	if got := f.Actors; len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Errorf("actors = %v, want [alice bob]", got)
	}
}

func TestListEventsRepoFilter(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	// A monorepo cross-app merge (repo set, service blank) must still be found
	// by repo — the whole point of the facet.
	seed := []*model.Event{
		testEvent("r:1", now, repo("acme/storefront"), service(""), kind(model.KindMerge)),
		testEvent("r:2", now, repo("acme/storefront"), service("checkout")),
		testEvent("r:3", now, repo("acme/api"), service("api")),
	}
	for _, e := range seed {
		if _, _, err := s.Ingest(ctx, e); err != nil {
			t.Fatalf("ingest %s: %v", e.DedupKey, err)
		}
	}

	got, _, err := s.ListEvents(ctx, Filter{Repos: []string{"acme/storefront"}})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("repo filter returned %d events, want 2: %+v", len(got), got)
	}
	for _, ev := range got {
		if ev.Repo != "acme/storefront" {
			t.Errorf("got repo %q, want acme/storefront", ev.Repo)
		}
	}
}

func TestListEventsActorFilter(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, _, err := s.Ingest(ctx, testEvent("act:1", now, actor("alice"))); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Ingest(ctx, testEvent("act:2", now, actor("bob"))); err != nil {
		t.Fatal(err)
	}

	got, _, err := s.ListEvents(ctx, Filter{Actors: []string{"alice"}})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(got) != 1 || got[0].Actor != "alice" {
		t.Fatalf("actor filter returned %d events: %+v", len(got), got)
	}
}

func TestDeployStats(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	dep := kind(model.KindDeploy)

	seed := []*model.Event{
		testEvent("d:1", base.Add(1*time.Hour), dep, env("prod"), service("api"), status(model.StatusSucceeded)),
		testEvent("d:2", base.Add(2*time.Hour), dep, env("prod"), service("web"), status(model.StatusSucceeded)),
		testEvent("d:3", base.Add(3*time.Hour), dep, env("prod"), service("api"), status(model.StatusFailed)), // latest prod
		testEvent("d:4", base.Add(1*time.Hour), dep, env("staging"), service("api"), status(model.StatusSucceeded)),
		testEvent("d:5", base.Add(1*time.Hour), dep, env(""), service("api"), status(model.StatusSucceeded)),       // unmapped: excluded
		testEvent("d:6", base.Add(1*time.Hour), kind(model.KindBuild), env("prod"), status(model.StatusSucceeded)), // not a deploy: excluded
	}
	for _, e := range seed {
		if _, _, err := s.Ingest(ctx, e); err != nil {
			t.Fatalf("ingest %s: %v", e.DedupKey, err)
		}
	}

	got, err := s.DeployStats(ctx, base, base.Add(24*time.Hour), AggScope{})
	if err != nil {
		t.Fatalf("DeployStats: %v", err)
	}
	if len(got.Envs) != 2 {
		t.Fatalf("got %d envs, want prod+staging only: %+v", len(got.Envs), got.Envs)
	}
	prod := got.Envs[0] // sorted by name: prod < staging
	if prod.Env != "prod" || prod.Total != 3 || prod.Succeeded != 2 || prod.Failed != 1 {
		t.Errorf("prod = %+v", prod)
	}
	if prod.Services != 2 { // api + web
		t.Errorf("prod services = %d, want 2", prod.Services)
	}
	if prod.LastStatus != "failed" || prod.LastTS == nil || !prod.LastTS.Equal(base.Add(3*time.Hour)) {
		t.Errorf("prod last = %v/%v, want failed @ +3h", prod.LastStatus, prod.LastTS)
	}
	staging := got.Envs[1]
	if staging.Env != "staging" || staging.Total != 1 || staging.Succeeded != 1 {
		t.Errorf("staging = %+v", staging)
	}
}

func TestFacetLinks(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	owner := func(v string) func(*model.Event) { return func(e *model.Event) { e.Owner = v } }
	for i, opts := range [][]func(*model.Event){
		{service("web"), repo("acme/storefront"), owner("frontend")},
		{service("web"), repo("acme/storefront"), owner("frontend")}, // same link twice
		{service("api"), repo("acme/platform"), owner("core")},
		{service("api"), repo(""), owner("core")}, // a reconcile that names no repo
		{service(""), repo("acme/infra"), owner("core")},
		{service(""), repo(""), owner("")}, // links nothing
	} {
		if _, _, err := s.Ingest(ctx, testEvent(string(rune('a'+i)), base, opts...)); err != nil {
			t.Fatal(err)
		}
	}
	f, err := s.Facets(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []FacetLink{
		{Service: "", Repo: "acme/infra", Owner: "core"},
		{Service: "api", Repo: "", Owner: "core"},
		{Service: "api", Repo: "acme/platform", Owner: "core"},
		{Service: "web", Repo: "acme/storefront", Owner: "frontend"},
	}
	if !reflect.DeepEqual(f.Links, want) {
		t.Errorf("links = %+v, want %+v", f.Links, want)
	}
}

// There can be more previews than the list has room for.
func TestFacetsKeepEnvsThatLast(t *testing.T) {
	s := openTestStore(t)
	events := make([]*model.Event, 0, MaxFacetValues+2)
	for i := range MaxFacetValues + 1 {
		events = append(events, testEvent(fmt.Sprint(i), time.Now(), func(e *model.Event) { e.Env = fmt.Sprintf("feat-%d", i) }))
	}
	events = append(events, testEvent("prod", time.Now(), func(e *model.Event) { e.Env = "prod" }))
	for _, e := range events {
		if _, _, err := s.Ingest(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	f, err := s.Facets(t.Context(), model.Previews{"feat-*"})
	if err != nil || len(f.Envs) != MaxFacetValues || f.Envs[0] != "prod" || f.Envs[1] != "feat-0" {
		t.Errorf("%d envs, %v…, %v", len(f.Envs), f.Envs[:2], err)
	}
}

// A rule can name a service after each object of Flux, also after one that only fetches charts.
func TestFluxObjectsAreNoServices(t *testing.T) {
	s := openTestStore(t)
	now := time.Now().UTC()
	owned := func(e *model.Event) { e.Owner = "core" }
	for _, e := range []*model.Event{
		testEvent("s:1", now, service("api"), owned),
		testEvent("s:2", now, service("web")),
		testEvent("s:3", now, service("charts"), kind(model.KindReconcile)),
		testEvent("s:4", now, service("flux-system"), kind(model.KindPush), fromFlux), // an image automation
		testEvent("s:5", now, service("jobs"), kind(model.KindPush), owned),
	} {
		if _, _, err := s.Ingest(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.ServicesFirstSeenSince(t.Context(), now.Add(-time.Hour)); err != nil || !slices.Equal(got, []string{"api", "jobs", "web"}) {
		t.Errorf("first seen: %q, %v", got, err)
	}
	if r, err := s.Doctor(t.Context(), now); err != nil || !slices.Equal(r.UnownedServices, []string{"web"}) {
		t.Errorf("without an owner: %+v, %v", r, err)
	}
}
