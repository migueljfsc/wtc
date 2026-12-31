package query

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func csContains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// The seeded timeline is one logical change (app sha aaa1111): build + push +
// two per-env bump merges + dev/staging/prod reconciles. They must collapse into
// a single changeset spanning all three envs, even though each env's deploy
// carries a different manifests revision.
func TestChangesets(t *testing.T) {
	st := seed(t)
	r, err := Changesets(context.Background(), st, resolver(t), t0.Add(-time.Hour), t0.Add(4*time.Hour), store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Changesets) != 1 {
		t.Fatalf("got %d changesets, want 1: %+v", len(r.Changesets), r.Changesets)
	}
	cs := r.Changesets[0]
	if cs.Sha != shaApp {
		t.Errorf("sha = %q, want the full form %q", cs.Sha, shaApp)
	}
	if !reflect.DeepEqual(cs.Services, []string{"demo-api"}) {
		t.Errorf("services = %v, want [demo-api]", cs.Services)
	}
	if !reflect.DeepEqual(cs.Envs, []string{"dev", "prod", "staging"}) {
		t.Errorf("envs = %v, want [dev prod staging]", cs.Envs)
	}
	for _, k := range []string{"build", "push", "merge", "deploy"} {
		if !csContains(cs.Kinds, k) {
			t.Errorf("kinds %v missing %s", cs.Kinds, k)
		}
	}
	if !cs.Deployed || cs.Failed {
		t.Errorf("deployed=%v failed=%v, want deployed=true failed=false", cs.Deployed, cs.Failed)
	}
	if cs.Events != 7 {
		t.Errorf("events = %d, want 7 (build+push+2 merges+3 deploys)", cs.Events)
	}
}

// The commit of a pull request that releases a version is no change of its own: it would be
// in progress for good. Neither is one that Flux made.
func TestReleaseCommitIsNoChange(t *testing.T) {
	const app, release, automated, other = "aaa1111aaa1111aaa1111aaa1111aaa1111aaaa", "bbb2222bbb2222bbb2222bbb2222bbb2222bbbb", "ccc3333ccc3333ccc3333ccc3333ccc3333cccc", "ddd4444ddd4444ddd4444ddd4444ddd4444dddd"
	bump := func(tag string) string {
		return `{"image_bumps":[{"file":"infrastructure/overlays/prod/kustomization.yaml","old":"1-0000000","new":"` + tag + `"}]}`
	}
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	push := func(sha, title string) model.Event {
		return model.Event{Kind: model.KindPush, Ref: sha, Title: title}
	}
	for name, tt := range map[string]struct {
		events []model.Event
		want   []string // each with the number of its events, and the envs that it reached
	}{
		"released by a pull request": {[]model.Event{
			push(app, "Cache prices (#1)"), {Kind: model.KindMerge, Ref: app, Title: "PR #1 merged: Cache prices"},
			{Kind: model.KindBuild, Ref: app, Service: "api"},
			push(release, "Release 2-aaa1111 (#2)"), {Kind: model.KindMerge, Ref: release, Title: "PR #2 merged: Release 2-aaa1111", Env: "prod", Service: "api", Payload: bump("2-aaa1111")},
		}, []string{app + " 4"}},
		"heard of the pull request first": {[]model.Event{
			push(app, "Cache prices"),
			{Kind: model.KindMerge, Ref: release, Title: "PR #2 merged: Release 2-aaa1111", Env: "prod", Service: "api", Payload: bump("2-aaa1111")}, push(release, "Release 2-aaa1111 (#2)"),
		}, []string{app + " 2"}},
		"released by Flux": {[]model.Event{
			push(app, "Cache prices"),
			{Kind: model.KindPush, Source: model.SourceFlux, Ref: automated[:7], Env: "dev", Service: "api", Title: "Image automation pushed", Payload: bump("2-aaa1111")}, push(automated, "Update images"),
			{Kind: model.KindDeploy, Source: model.SourceFlux, Ref: automated, Env: "dev", Service: "api"},
		}, []string{app + " 3 dev"}},
		"a tag that names no commit": {[]model.Event{
			push(release, "Release 1.2.3 (#2)"), {Kind: model.KindMerge, Ref: release, Title: "PR #2 merged: Release 1.2.3", Env: "prod", Service: "api", Payload: bump("1.2.3")},
		}, []string{release + " 2"}},
		"other manifests": {[]model.Event{
			push(other, "More replicas (#3)"), {Kind: model.KindMerge, Ref: other, Title: "PR #3 merged: More replicas", Env: "prod", Service: "api"},
		}, []string{other + " 2"}},
	} {
		t.Run(name, func(t *testing.T) {
			st := doraStore(t)
			for i, e := range tt.events {
				e.DedupKey, e.TS, e.Repo = fmt.Sprint(i), base.Add(time.Duration(i)*time.Second), "acme/api"
				if e.Source == "" {
					e.Source = model.SourceGitHub
				}
				ingestEv(t, st, &e)
			}
			r, err := Changesets(t.Context(), st, resolver(t), base.Add(-time.Hour), base.Add(time.Hour), store.AggScope{}, model.DefaultPreviews)
			if err != nil {
				t.Fatal(err)
			}
			got := []string{}
			for _, c := range r.Changesets {
				got = append(got, strings.TrimSpace(fmt.Sprintf("%s %d %s", c.Sha, c.Events, strings.Join(c.Envs, ","))))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// A build plus a failed deploy carrying the same sha in its artifact tag folds
// into one changeset flagged failed, with no env reached.
func TestChangesetFailedRollup(t *testing.T) {
	st := doraStore(t)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ingestEv(t, st, &model.Event{DedupKey: "b", Source: model.SourceGitHub, Kind: model.KindBuild, Service: "api", Ref: "abcdef1234567890abcdef1234567890abcdef12", TS: base})
	ingestEv(t, st, &model.Event{DedupKey: "d", Source: model.SourceFlux, Kind: model.KindDeploy, Env: "prod", Service: "api", Status: model.StatusFailed, Artifact: "registry/api:sha-abcdef1", TS: base.Add(time.Minute)})

	r, err := Changesets(context.Background(), st, resolver(t), base.Add(-time.Hour), base.Add(time.Hour), store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Changesets) != 1 {
		t.Fatalf("want 1 changeset, got %d: %+v", len(r.Changesets), r.Changesets)
	}
	cs := r.Changesets[0]
	if !cs.Failed {
		t.Error("a failed deploy must set Failed=true")
	}
	if cs.Deployed {
		t.Error("a failed deploy is not a succeeded deploy")
	}
	if len(cs.Envs) != 0 {
		t.Errorf("envs = %v, want none (the deploy failed)", cs.Envs)
	}
	if cs.Events != 2 {
		t.Errorf("events = %d, want 2 (build + failed deploy)", cs.Events)
	}
}

// The scope narrows changesets at the change level: keep changes that reached a
// scoped env / touched a scoped service, without dropping their env-less build.
func TestChangesetsScoped(t *testing.T) {
	st := seed(t)
	ctx := context.Background()
	win := func(scope store.AggScope) []Changeset {
		r, err := Changesets(ctx, st, resolver(t), t0.Add(-time.Hour), t0.Add(4*time.Hour), scope, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		return r.Changesets
	}

	// The seed's one changeset touches demo-api across dev/staging/prod.
	if got := win(store.AggScope{Services: []string{"demo-api"}}); len(got) != 1 {
		t.Errorf("service=demo-api => %d changesets, want 1", len(got))
	}
	if got := win(store.AggScope{Services: []string{"demo-web"}}); len(got) != 0 {
		t.Errorf("service=demo-web => %d changesets, want 0 (not part of a changeset)", len(got))
	}
	if got := win(store.AggScope{Envs: []string{"prod"}}); len(got) != 1 {
		t.Errorf("env=prod => %d changesets, want 1 (reached prod)", len(got))
	}
	if got := win(store.AggScope{Envs: []string{"canary"}}); len(got) != 0 {
		t.Errorf("env=canary => %d changesets, want 0", len(got))
	}
	// Its build carries no env, but the change still survives an env scope —
	// filtering is change-level, and the build's kind is still present.
	cs := win(store.AggScope{Envs: []string{"prod"}})[0]
	if !csContains(cs.Kinds, "build") {
		t.Errorf("env-scoped change lost its build event: kinds=%v", cs.Kinds)
	}
}

// Stages carry each env's current state for one commit: the latest deploy by
// source time wins, whatever order events arrive in, but a cluster or service
// that is still failing is never hidden by a healthy one.
func TestChangesetStages(t *testing.T) {
	const sha = "abcdef1234567890abcdef1234567890abcdef12"
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	at := func(min int) time.Time { return base.Add(time.Duration(min) * time.Minute) }
	deploy := func(key, env, cluster string, status model.Status, min int) *model.Event {
		return &model.Event{DedupKey: key, Source: model.SourceFlux, Kind: model.KindDeploy, Env: env, Cluster: cluster,
			Service: "api", Status: status, Artifact: "registry/api:sha-abcdef1", URL: "https://ci/" + key, TS: at(min)}
	}
	type stage struct {
		env    string
		status model.Status
		min    int
		url    string
	}
	tests := []struct {
		name   string
		events []*model.Event
		want   []stage
	}{
		{"no deploys", nil, []stage{}},
		{"failure then success", []*model.Event{
			deploy("a", "dev", "", model.StatusFailed, 1), deploy("b", "dev", "", model.StatusSucceeded, 5),
		}, []stage{{"dev", model.StatusSucceeded, 5, "https://ci/b"}}},
		{"success then failure", []*model.Event{
			deploy("a", "dev", "", model.StatusSucceeded, 1), deploy("b", "dev", "", model.StatusFailed, 5),
		}, []stage{{"dev", model.StatusFailed, 5, "https://ci/b"}}},
		{"older deploy arriving late", []*model.Event{
			deploy("b", "dev", "", model.StatusSucceeded, 5), deploy("a", "dev", "", model.StatusFailed, 1),
		}, []stage{{"dev", model.StatusSucceeded, 5, "https://ci/b"}}},
		{"one of two clusters still failing", []*model.Event{
			deploy("a", "prod", "eu", model.StatusFailed, 1), deploy("b", "prod", "us", model.StatusSucceeded, 5),
		}, []stage{{"prod", model.StatusFailed, 1, "https://ci/a"}}},
		{"one of two clusters still deploying", []*model.Event{
			deploy("a", "prod", "eu", model.StatusStarted, 1), deploy("b", "prod", "us", model.StatusSucceeded, 5),
		}, []stage{{"prod", model.StatusStarted, 1, "https://ci/a"}}},
		{"in progress, several envs", []*model.Event{
			deploy("a", "dev", "", model.StatusSucceeded, 1), deploy("b", "prod", "", model.StatusStarted, 5),
		}, []stage{{"dev", model.StatusSucceeded, 1, "https://ci/a"}, {"prod", model.StatusStarted, 5, "https://ci/b"}}},
		{"deploy with no env is no stage", []*model.Event{deploy("a", "", "", model.StatusSucceeded, 1)}, []stage{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := doraStore(t)
			ingestEv(t, st, &model.Event{DedupKey: "build", Source: model.SourceGitHub, Kind: model.KindBuild, Service: "api",
				Status: model.StatusSucceeded, Ref: sha, URL: "https://ci/build", TS: base})
			for _, e := range tt.events {
				ingestEv(t, st, e)
			}
			r, err := Changesets(context.Background(), st, resolver(t), at(-60), at(60), store.AggScope{}, model.DefaultPreviews)
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Changesets) != 1 {
				t.Fatalf("got %d changesets, want 1", len(r.Changesets))
			}
			cs := r.Changesets[0]
			got := make([]stage, 0, len(cs.Stages))
			for _, s := range cs.Stages {
				got = append(got, stage{s.Env, s.Status, int(s.TS.Sub(base).Minutes()), s.URL})
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("stages = %+v, want %+v", got, tt.want)
			}
			if cs.Stages == nil {
				t.Error("stages must be an array, never null")
			}
			if cs.Build == nil || cs.Build.Status != model.StatusSucceeded || !cs.Build.TS.Equal(base) || cs.Build.URL != "https://ci/build" {
				t.Errorf("build = %+v, want the build event's state", cs.Build)
			}
		})
	}
}

// A failed deploy still says which cluster it was for: Changeset.Clusters only
// holds the ones it succeeded in.
func TestChangesetStageClusters(t *testing.T) {
	st := doraStore(t)
	ts := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for _, d := range []struct {
		cluster string
		status  model.Status
	}{{"us", model.StatusFailed}, {"eu", model.StatusSucceeded}} {
		ingestEv(t, st, &model.Event{DedupKey: d.cluster, Source: model.SourceFlux, Kind: model.KindDeploy, Env: "prod",
			Cluster: d.cluster, Service: "api", Status: d.status, Artifact: "registry/api:sha-abcdef1", TS: ts})
	}
	r, err := Changesets(context.Background(), st, resolver(t), ts.Add(-time.Hour), ts.Add(time.Hour), store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Changesets[0].Stages[0].Clusters; !reflect.DeepEqual(got, []string{"eu", "us"}) {
		t.Errorf("clusters = %v, want both that were attempted", got)
	}
}

// One commit runs several workflows, and each can run more than once.
func TestChangesetBuild(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	build := func(key, title, service string, status model.Status, min int) *model.Event {
		return &model.Event{DedupKey: key, Source: model.SourceGitHub, Kind: model.KindBuild, Repo: "acme/api", Service: service,
			Title: title, Status: status, Ref: "abcdef1234567890abcdef1234567890abcdef12", URL: key,
			TS: base.Add(time.Duration(min) * time.Minute)}
	}
	tests := []struct {
		name   string
		events []*model.Event
		want   string
	}{
		{"a failed image build outranks a later lint", []*model.Event{
			build("image", "Build #7 failure (main)", "", model.StatusFailed, 1),
			build("lint", "Lint #9 success (main)", "", model.StatusSucceeded, 5)}, "image"},
		{"a new run of the same workflow settles it", []*model.Event{
			build("first", "Build #7 failure (main)", "", model.StatusFailed, 1),
			build("second", "Build #8 success (main)", "", model.StatusSucceeded, 5)}, "second"},
		{"services build separately", []*model.Event{
			build("api", "build", "api", model.StatusFailed, 1),
			build("web", "build", "web", model.StatusSucceeded, 5)}, "api"},
		{"free-form titles count as one build", []*model.Event{
			build("a", "build 12 broke", "api", model.StatusFailed, 1),
			build("b", "build 13", "api", model.StatusSucceeded, 5)}, "b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := doraStore(t)
			for _, e := range tt.events {
				ingestEv(t, st, e)
			}
			r, err := Changesets(context.Background(), st, resolver(t), base.Add(-time.Hour), base.Add(time.Hour), store.AggScope{}, model.DefaultPreviews)
			if err != nil {
				t.Fatal(err)
			}
			if b := r.Changesets[0].Build; b == nil || b.URL != tt.want {
				t.Errorf("build = %+v, want %s", b, tt.want)
			}
		})
	}
}

// Without a pull request, the commit says best what the change is.
func TestChangesetTitle(t *testing.T) {
	h := newHistory(t)
	h.put("CI #7 success (main)", 5, model.KindBuild, func(e *model.Event) { e.Ref = sha40("aaaaaaa") })
	h.put("feat: faster search", 5.1, model.KindPush, func(e *model.Event) { e.Ref = sha40("aaaaaaa") })
	h.deploy("api", "dev", "aaaaaaa", 4)
	h.put("Automated image update", 4.1, model.KindPush, func(e *model.Event) {
		e.Ref, e.Payload = sha40("ccccccc"), strings.ReplaceAll(bump, "aaa1111", "bbbbbbb")
	})
	h.put("CI #8 success (main)", 4.2, model.KindBuild, func(e *model.Event) { e.Ref = sha40("bbbbbbb") })

	r, err := Changesets(t.Context(), h.st, resolver(t), pnow.AddDate(0, 0, -1), pnow, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range r.Changesets {
		got[short(c.Sha)] = c.Title
	}
	if want := map[string]string{"aaaaaaa": "feat: faster search", "bbbbbbb": "CI #8 success (main)"}; !maps.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
