package normalize

import (
	"reflect"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

func relabel(t *testing.T, e *Engine, ev model.Event) (model.Event, bool) {
	t.Helper()
	now, changed, err := e.Relabel(ev)
	if err != nil {
		t.Fatal(err)
	}
	return now, changed
}

// Whatever rules an event came in under, it ends up as if it came in under today's.
func TestRelabelIsAsIfItCameInToday(t *testing.T) {
	byRepo := Rule{Match: RuleMatch{Source: "github"}, Set: RuleSet{Service: `{{ trimPrefix .Repo "acme/" }}`}}
	byPath := func(glob, env string) Rule {
		return Rule{Match: RuleMatch{Paths: []string{glob}}, Set: RuleSet{Env: env}}
	}
	alias := Rule{Match: RuleMatch{Source: "github", Repo: "acme/shop-frontend"}, Set: RuleSet{Service: "shop"}}
	staging, prod := byPath("**/staging/**", "staging"), byPath("**/prod/**", "prod")
	named := "prod"
	events := map[string]struct {
		ev    model.Event
		facts Facts
	}{
		"a build": {model.Event{Source: "github", Kind: model.KindBuild, Title: "CI", Actor: "ann"}, Facts{Source: "github", Repo: "acme/shop-frontend"}},
		"a deploy": {model.Event{Source: "flux", Kind: model.KindDeploy, Title: "apps", Cluster: "eu"},
			Facts{Source: "flux", Cluster: "eu", ObjectKind: "Kustomization", ObjectName: "shop", Namespace: "flux-system"}},
		"a change of two environments": {model.Event{Source: "github", Kind: model.KindMerge, Title: "Release"}, Facts{
			Source: "github", Repo: "acme/shop-frontend", Paths: []string{"k/staging/a.yaml", "k/prod/a.yaml", "k/prod/db.yaml"},
			ImageBumps: []model.ImageBump{
				{File: "k/staging/a.yaml", New: "v2", Image: "acme/shop"}, {File: "k/prod/a.yaml", New: "v1", Image: "acme/shop"},
				{File: "k/prod/db.yaml", New: "16.2", Image: "postgres"},
			}}},
		"a file that names its environment": {model.Event{Source: "github", Kind: model.KindMerge, Title: "Release"}, Facts{
			Source: "github", Repo: "acme/shop-frontend", Paths: []string{"versions.yaml"},
			ImageBumps: []model.ImageBump{{File: "versions.yaml", New: "v2", Env: &named}}}},
		"a preview": {model.Event{Source: "flux", Kind: model.KindDeploy, Title: "pr", Cluster: "eu"},
			Facts{Source: "flux", Cluster: "eu", ObjectName: "shop", ChangeRequest: "12"}},
	}
	sets := map[string][]Rule{
		"none":        nil,
		"by repo":     {byRepo},
		"paths":       {byRepo, staging, prod},
		"alias":       {alias, byRepo, staging, prod},
		"one env":     {alias, prod},
		"by cluster":  {{Match: RuleMatch{Source: "flux"}, Set: RuleSet{Env: "{{ .Cluster }}", Service: "{{ .ObjectName }}", Actor: "flux", Namespace: "apps"}}},
		"other names": {{Match: RuleMatch{Source: "*"}, Set: RuleSet{Env: "all", Service: "everything", Cluster: "one", Actor: "someone"}}},
	}
	owners := WithOwnerResolver(func(service, _ string) string {
		return map[string]string{"shop": "team-shop", "shop-frontend": "team-web", "everything": "team-all"}[service]
	})
	for what, c := range events {
		for from, before := range sets {
			for to, after := range sets {
				old, err := NewEngine(before, owners)
				if err != nil {
					t.Fatal(err)
				}
				current, err := NewEngine(after, owners)
				if err != nil {
					t.Fatal(err)
				}
				stored, want := c.ev, c.ev
				if err := old.Apply(&stored, c.facts); err != nil {
					t.Fatal(err)
				}
				if err := current.Apply(&want, c.facts); err != nil {
					t.Fatal(err)
				}
				got, changed := relabel(t, current, stored)
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s, from %q to %q:\ngot  %+v\nwant %+v", what, from, to, got, want)
				}
				if changed != !reflect.DeepEqual(stored, want) {
					t.Errorf("%s, from %q to %q: changed = %v", what, from, to, changed)
				}
			}
		}
	}
}

func TestRelabelKeeps(t *testing.T) {
	engine := func(owner string, rules ...Rule) *Engine {
		t.Helper()
		e, err := NewEngine(rules, WithOwnerResolver(func(service, _ string) string {
			if service == "" {
				return ""
			}
			return owner + "-" + service
		}))
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	set := func(s RuleSet) Rule { return Rule{Match: RuleMatch{Source: "ci"}, Set: s} }
	paths := func(service string) []Rule {
		return []Rule{
			{Match: RuleMatch{Paths: []string{"a/**"}}, Set: RuleSet{Env: "dev", Service: "api"}},
			{Match: RuleMatch{Paths: []string{"b/**"}}, Set: RuleSet{Env: "prod", Service: service}},
		}
	}
	stored := func(e *Engine, ev model.Event, f Facts) model.Event {
		t.Helper()
		f.Source, ev.Title = "ci", "t"
		if err := e.Apply(&ev, f); err != nil {
			t.Fatal(err)
		}
		return ev
	}

	// What the source said, even if a rule says something else now.
	ev := stored(engine("old"), model.Event{Kind: model.KindBuild, Env: "prod", Actor: "ann"}, Facts{})
	if got, changed := relabel(t, engine("old", set(RuleSet{Env: "dev", Actor: "bot", Kind: "deploy"})), ev); changed {
		t.Errorf("the source's own words: %+v", got)
	}

	// What an earlier delivery about the same change said and the last one didn't.
	ev = stored(engine("old", set(RuleSet{Env: "dev"})), model.Event{Kind: model.KindBuild}, Facts{})
	ev.Actor = "ann"
	if got, changed := relabel(t, engine("old"), ev); !changed || got.Env != "" || got.Actor != "ann" {
		t.Errorf("an earlier delivery: %+v", got)
	}

	// A kind that turned out later.
	ev = stored(engine("old"), model.Event{Kind: model.KindDeploy}, Facts{})
	ev.Kind = model.KindReconcile
	if got, _ := relabel(t, engine("old", set(RuleSet{Env: "dev"})), ev); got.Env != "dev" || got.Kind != model.KindReconcile {
		t.Errorf("a kind that turned out later: %+v", got)
	}
	// An event always has one.
	ev = stored(engine("old", set(RuleSet{Kind: "deploy"})), model.Event{}, Facts{})
	if got, _ := relabel(t, engine("old"), ev); got.Kind != model.KindDeploy {
		t.Errorf("no kind: %+v", got)
	}

	// Who owned a service at the time, as long as it's the same service.
	ev = stored(engine("old", paths("web")...), model.Event{Kind: model.KindMerge}, Facts{Paths: []string{"a/x", "b/x"}})
	got, changed := relabel(t, engine("new", paths("shop")...), ev)
	want := []model.Place{{Env: "dev", Service: "api", Owner: "old-api"}, {Env: "prod", Service: "shop", Owner: "new-shop"}}
	if !changed || got.Owner != "old-api" || !reflect.DeepEqual(got.Places, want) {
		t.Errorf("owners: %q %+v", got.Owner, got.Places)
	}
	if got, changed = relabel(t, engine("new", paths("web")...), ev); changed {
		t.Errorf("another owner alone: %q %+v", got.Owner, got.Places)
	}

	// Events without facts, such as those of wtc record, never saw a rule.
	ev = model.Event{Source: "manual", Kind: model.KindManual, Title: "t"}
	if got, changed = relabel(t, engine("new", Rule{Set: RuleSet{Env: "dev"}}), ev); changed {
		t.Errorf("no facts: %+v", got)
	}
	ev.Facts = "{"
	if _, _, err := engine("new").Relabel(ev); err == nil {
		t.Error("damaged facts went unnoticed")
	}
}

// Which environment a version is for can change while the event stays in the same ones.
func TestRelabelSeesWhatOnlyConcernsImages(t *testing.T) {
	engine := func(glob string) *Engine {
		t.Helper()
		e, err := NewEngine([]Rule{{Match: RuleMatch{Paths: []string{glob}}, Set: RuleSet{Env: "prod"}}, {Set: RuleSet{Service: "shop"}}})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	ev := model.Event{Source: "github", Kind: model.KindMerge, Title: "Release"}
	if err := engine("k/**").Apply(&ev, Facts{Source: "github", Repo: "acme/shop", Paths: []string{"k/prod/a.yaml", "k/base/a.yaml"},
		ImageBumps: []model.ImageBump{{File: "k/prod/a.yaml", New: "v2"}, {File: "k/base/a.yaml", New: "v1"}}}); err != nil {
		t.Fatal(err)
	}
	now, changed := relabel(t, engine("k/prod/**"), ev)
	if !changed || !reflect.DeepEqual(now.Places, ev.Places) || now.Env != ev.Env {
		t.Fatalf("changed %v, %+v", changed, now)
	}
	if bumps := now.ImageBumps(); len(bumps) != 2 || *bumps[0].Env != "prod" || *bumps[1].Env != "" {
		t.Errorf("%s", now.Payload)
	}
}
