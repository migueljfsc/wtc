package normalize

import (
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

func mustEngine(t *testing.T, rules []Rule) *Engine {
	t.Helper()
	e, err := NewEngine(rules)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	return e
}

func apply(t *testing.T, e *Engine, ev *model.Event, f Facts) *model.Event {
	t.Helper()
	if err := e.Apply(ev, f); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return ev
}

func TestEngineRules(t *testing.T) {
	rules := []Rule{
		{Match: RuleMatch{Source: "flux", Cluster: "prod"}, Set: RuleSet{Env: "prod"}},
		{Match: RuleMatch{Source: "github", Event: "workflow_run"}, Set: RuleSet{Kind: "build", Service: `{{ trimPrefix .Repo "org/" }}`}},
		{Match: RuleMatch{Source: "github", Paths: []string{"infrastructure/overlays/prod/**"}}, Set: RuleSet{Env: "prod"}},
		{Match: RuleMatch{Source: "github", Paths: []string{"infrastructure/overlays/staging/**"}}, Set: RuleSet{Env: "staging"}},
		{Match: RuleMatch{Repo: "org/app-*"}, Set: RuleSet{Actor: "fallback-actor", Env: "dev"}},
	}
	e := mustEngine(t, rules)

	t.Run("cluster to env", func(t *testing.T) {
		ev := apply(t, e, &model.Event{}, Facts{Source: "flux", Cluster: "prod"})
		if ev.Env != "prod" {
			t.Errorf("Env = %q, want prod", ev.Env)
		}
	})

	t.Run("workflow fact matches and templates", func(t *testing.T) {
		e := mustEngine(t, []Rule{
			{Match: RuleMatch{Source: "github", Workflow: "demo-*"}, Set: RuleSet{Service: "{{ .Workflow }}"}},
		})
		ev := apply(t, e, &model.Event{}, Facts{Source: "github", Workflow: "demo-api"})
		if ev.Service != "demo-api" {
			t.Errorf("Service = %q, want demo-api", ev.Service)
		}
		ev = apply(t, e, &model.Event{}, Facts{Source: "github", Workflow: "ci"})
		if ev.Service != "" {
			t.Errorf("Service = %q, non-demo workflow must not match", ev.Service)
		}
	})

	t.Run("template service from repo", func(t *testing.T) {
		ev := apply(t, e, &model.Event{}, Facts{Source: "github", Repo: "org/app-api", Event: "workflow_run"})
		if ev.Kind != model.KindBuild || ev.Service != "app-api" {
			t.Errorf("kind=%s service=%q, want build/app-api", ev.Kind, ev.Service)
		}
	})

	t.Run("path rule any-match", func(t *testing.T) {
		ev := apply(t, e, &model.Event{}, Facts{
			Source: "github", Repo: "org/app-api",
			Paths: []string{"README.md", "infrastructure/overlays/prod/kustomization.yaml"},
		})
		if ev.Env != "prod" {
			t.Errorf("Env = %q, want prod (any path matches)", ev.Env)
		}
	})

	t.Run("first writer wins across rules", func(t *testing.T) {
		// prod path rule (earlier) must beat the org/app-* env=dev fallback.
		ev := apply(t, e, &model.Event{}, Facts{
			Source: "github", Repo: "org/app-api",
			Paths: []string{"infrastructure/overlays/prod/x.yaml"},
		})
		if ev.Env != "prod" {
			t.Errorf("Env = %q, want prod (first rule wins)", ev.Env)
		}
		if ev.Actor != "fallback-actor" {
			t.Errorf("Actor = %q — later rules must still fill OTHER unset fields", ev.Actor)
		}
	})

	t.Run("parser-set fields not overwritten", func(t *testing.T) {
		ev := apply(t, e, &model.Event{Kind: model.KindMerge, Env: "staging"},
			Facts{Source: "github", Event: "workflow_run", Repo: "org/app-api"})
		if ev.Kind != model.KindMerge || ev.Env != "staging" {
			t.Errorf("kind=%s env=%q — rules must not clobber set fields", ev.Kind, ev.Env)
		}
	})

	t.Run("truncated paths skip path rules", func(t *testing.T) {
		ev := apply(t, e, &model.Event{}, Facts{
			Source: "github", Repo: "other/repo", PathsTruncated: true,
			Paths: []string{"infrastructure/overlays/prod/x.yaml"}, // must be ignored
		})
		if ev.Env != "" {
			t.Errorf("Env = %q, want \"\" (truncated list must not route)", ev.Env)
		}
	})

	t.Run("no match leaves env empty", func(t *testing.T) {
		ev := apply(t, e, &model.Event{}, Facts{Source: "github", Repo: "other/repo", Paths: []string{"src/main.go"}})
		if ev.Env != "" {
			t.Errorf("Env = %q, want \"\" (never guess)", ev.Env)
		}
	})

	t.Run("repo defaults from fact, not inferred by rules", func(t *testing.T) {
		ev := apply(t, e, &model.Event{}, Facts{Source: "github", Repo: "acme/storefront"})
		if ev.Repo != "acme/storefront" {
			t.Errorf("Repo = %q, want acme/storefront (raw fact persisted)", ev.Repo)
		}
	})

	t.Run("empty repo fact leaves repo empty", func(t *testing.T) {
		ev := apply(t, e, &model.Event{}, Facts{Source: "flux", Cluster: "prod"})
		if ev.Repo != "" {
			t.Errorf("Repo = %q, want \"\" (cluster-side events carry no repo)", ev.Repo)
		}
	})

	t.Run("invalid kind from rule ignored", func(t *testing.T) {
		bad := mustEngine(t, []Rule{{Match: RuleMatch{Source: "github"}, Set: RuleSet{Kind: "notakind"}}})
		ev := apply(t, bad, &model.Event{}, Facts{Source: "github"})
		if ev.Kind != "" {
			t.Errorf("Kind = %q, want unchanged", ev.Kind)
		}
	})
}

func TestEngineRedactsAfterRules(t *testing.T) {
	e := mustEngine(t, nil)
	ev := &model.Event{Title: "set password=hunter2"}
	_ = apply(t, e, ev, Facts{})
	if ev.Title != "set password=[REDACTED]" {
		t.Errorf("Title = %q — Apply must end with redaction", ev.Title)
	}
}

// The event is stored all the same, and may be filed right once the rule is.
func TestAFailingRuleHidesNothingAndRevealsNothing(t *testing.T) {
	e := mustEngine(t, []Rule{{Set: RuleSet{Service: `{{ regexReplace .Repo "(" "" }}`}}})
	ev := &model.Event{Title: "deploy with password=hunter2"}
	if err := e.Apply(ev, Facts{Source: "github", Repo: "acme/api"}); err == nil {
		t.Fatal("no error")
	}
	if ev.Title != "deploy with password=[REDACTED]" || ev.Repo != "acme/api" || ev.Facts == "" {
		t.Errorf("%+v", ev)
	}
	if now, changed, err := mustEngine(t, []Rule{{Set: RuleSet{Service: "api"}}}).Relabel(*ev); err != nil || !changed || now.Service != "api" {
		t.Errorf("%+v, %v", now, err)
	}
}

func TestCompileGlob(t *testing.T) {
	tests := []struct {
		pattern, s string
		want       bool
	}{
		{"infrastructure/overlays/prod/**", "infrastructure/overlays/prod/deploy.yaml", true},
		{"infrastructure/overlays/prod/**", "infrastructure/overlays/prod/a/b/c.yaml", true},
		{"infrastructure/overlays/prod/**", "infrastructure/overlays/staging/deploy.yaml", false},
		{"org/app-*", "org/app-api", true},
		{"org/app-*", "org/app-api/nested", false}, // * stops at /
		{"org/**", "org/app-api/nested", true},
		{"exact", "exact", true},
		{"exact", "exact-not", false},
		{"a.b", "aXb", false}, // dot is literal
		// Multi-byte UTF-8 must survive compilation byte-for-byte: converting a
		// byte to a rune instead of slicing re-encodes it and nothing matches.
		{"org/café-*", "org/café-api", true},
		{"org/café-*", "org/cafe-api", false},
	}
	for _, tt := range tests {
		re, err := CompileGlob(tt.pattern)
		if err != nil {
			t.Fatalf("CompileGlob(%q): %v", tt.pattern, err)
		}
		if got := re.MatchString(tt.s); got != tt.want {
			t.Errorf("glob %q vs %q = %v, want %v", tt.pattern, tt.s, got, tt.want)
		}
	}
}

func TestNewEngineErrors(t *testing.T) {
	if _, err := NewEngine([]Rule{{Set: RuleSet{Service: "{{ .Broken"}}}); err == nil {
		t.Error("bad template: want error at NewEngine time")
	}
}

func TestEngineOwnerResolver(t *testing.T) {
	resolver := func(service, repo string) string {
		switch {
		case service == "api":
			return "platform"
		case repo == "acme/legacy":
			return "legacy-team"
		}
		return ""
	}
	rules := []Rule{
		{Match: RuleMatch{Source: "github", Event: "workflow_run"}, Set: RuleSet{Service: `{{ trimPrefix .Repo "acme/" }}`}},
	}
	e, err := NewEngine(rules, WithOwnerResolver(resolver))
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	// service inferred = "api" → owner resolved from the service.
	ev := apply(t, e, &model.Event{}, Facts{Source: "github", Event: "workflow_run", Repo: "acme/api"})
	if ev.Service != "api" {
		t.Fatalf("service = %q, want api", ev.Service)
	}
	if ev.Owner != "platform" {
		t.Errorf("owner = %q, want platform (from service)", ev.Owner)
	}

	// service has no owner mapping → repo fallback wins.
	ev2 := apply(t, e, &model.Event{}, Facts{Source: "github", Event: "workflow_run", Repo: "acme/legacy"})
	if ev2.Owner != "legacy-team" {
		t.Errorf("owner = %q, want legacy-team (repo fallback)", ev2.Owner)
	}

	// no resolver configured → owner stays "".
	bare := mustEngine(t, rules)
	evb := apply(t, bare, &model.Event{}, Facts{Source: "github", Event: "workflow_run", Repo: "acme/api"})
	if evb.Owner != "" {
		t.Errorf("owner without resolver = %q, want empty", evb.Owner)
	}

	// a normalizer that already set owner wins (first-writer-wins).
	pre := apply(t, e, &model.Event{Owner: "preset-team"}, Facts{Source: "github", Event: "workflow_run", Repo: "acme/api"})
	if pre.Owner != "preset-team" {
		t.Errorf("preset owner overwritten = %q, want preset-team", pre.Owner)
	}
}

// A preview usually runs in the cluster of an environment that lasts, whose rule would
// take it for one of its deploys.
func TestPreviewsHaveAnEnvironmentOfTheirOwn(t *testing.T) {
	cluster := Rule{Match: RuleMatch{Source: "flux", Cluster: "dev"}, Set: RuleSet{Env: "dev"}}
	service := Rule{Match: RuleMatch{Source: "flux"}, Set: RuleSet{Service: "{{ .ObjectName }}"}}
	preview := Facts{Source: "flux", Cluster: "dev", Namespace: "feat-12-cart", ObjectName: "shop-12", ChangeRequest: "12"}
	for name, tt := range map[string]struct {
		rules        []Rule
		facts        Facts
		env, service string
	}{
		"by itself":   {[]Rule{cluster, service}, preview, "pr-12", "shop-12"},
		"without any": {nil, preview, "pr-12", ""},
		"not one":     {[]Rule{cluster, service}, Facts{Source: "flux", Cluster: "dev", ObjectName: "shop"}, "dev", "shop"},
		"as a rule for previews says": {[]Rule{cluster, service, {
			Match: RuleMatch{ChangeRequest: "*"},
			Set:   RuleSet{Env: "{{ .Namespace }}", Service: `{{ trimSuffix .ObjectName (print "-" .ChangeRequest) }}`},
		}}, preview, "feat-12-cart", "shop"},
		"a rule for others": {[]Rule{{Match: RuleMatch{ChangeRequest: "13"}, Set: RuleSet{Env: "x"}}, cluster}, preview, "pr-12", ""},
		"no preview, no such rule": {[]Rule{{Match: RuleMatch{ChangeRequest: "*"}, Set: RuleSet{Env: "x"}}, cluster},
			Facts{Source: "flux", Cluster: "dev"}, "dev", ""},
	} {
		e := mustEngine(t, tt.rules)
		ev := apply(t, e, &model.Event{Kind: model.KindDeploy}, tt.facts)
		if ev.Env != tt.env || ev.Service != tt.service {
			t.Errorf("%s: env %q, service %q; want %q, %q", name, ev.Env, ev.Service, tt.env, tt.service)
		}
		// explain says the same.
		trace, err := e.Explain(tt.facts, map[string]string{"kind": "deploy"})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range trace {
			if f.Field == "env" && (f.Value != tt.env || (f.Origin == "change_request") != (tt.env == "pr-12")) {
				t.Errorf("%s: %+v", name, f)
			}
			if f.Field == "service" && f.Value != tt.service {
				t.Errorf("%s: %+v", name, f)
			}
		}
	}
}

// A GitHub environment is often no place where anything runs, such as "npm-publish". So a
// deployment to one is a deploy only if a rule says which environment it is.
func TestRulesNameTheEnvironmentsOfGitHub(t *testing.T) {
	e, err := NewEngine([]Rule{
		{Match: RuleMatch{Repo: "acme/shop", Environment: "production", Branch: "main"}, Set: RuleSet{Env: "prod"}},
		{Match: RuleMatch{Repo: "acme/shop", Environment: "admin-*", Workflow: "Deploy admin"}, Set: RuleSet{Env: "prod", Service: "admin"}},
		{Match: RuleMatch{Repo: "acme/web", Environment: "*"}, Set: RuleSet{Env: "{{ .Environment }}"}},
		{Match: RuleMatch{Source: "github"}, Set: RuleSet{Service: "shop"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		facts       Facts
		could, does bool
		env         string
	}{
		"the one it names":         {Facts{Repo: "acme/shop", Environment: "production", Branch: "main"}, true, true, "prod"},
		"a pull request":           {Facts{Repo: "acme/shop", Environment: "production", Branch: "fix"}, false, false, ""},
		"no rule for it":           {Facts{Repo: "acme/shop", Environment: "npm-publish", Branch: "main"}, false, false, ""},
		"the workflow isn't known": {Facts{Repo: "acme/shop", Environment: "admin-eu"}, true, false, ""},
		"another workflow":         {Facts{Repo: "acme/shop", Environment: "admin-eu", Workflow: "Plan"}, false, false, ""},
		"its workflow":             {Facts{Repo: "acme/shop", Environment: "admin-eu", Workflow: "Deploy admin"}, true, true, "prod"},
		"GitHub ignores the case":  {Facts{Repo: "acme/shop", Environment: "Production", Branch: "main"}, true, true, "prod"},
		"any":                      {Facts{Repo: "acme/web", Environment: "staging"}, true, true, "staging"},
		"no deployment":            {Facts{Repo: "acme/web"}, false, false, ""},
		"another repo":             {Facts{Repo: "acme/docs", Environment: "production", Branch: "main"}, false, false, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tt.facts.Source = "github"
			if could := e.CouldDeploy(tt.facts); could != tt.could {
				t.Errorf("CouldDeploy = %v", could)
			}
			if does := e.Deploys(tt.facts); does != tt.does {
				t.Errorf("Deploys = %v", does)
			}
			ev := &model.Event{}
			if err := e.Infer(ev, tt.facts); err != nil || ev.Env != tt.env {
				t.Errorf("env = %q, %v, want %q", ev.Env, err, tt.env)
			}
		})
	}
	for repo, want := range map[string]string{"acme/shop": "admin-* production", "acme/web": "*", "acme/docs": ""} {
		if got := strings.Join(e.Environments(repo), " "); got != want {
			t.Errorf("environments of %s: %q, want %q", repo, got, want)
		}
	}
}
