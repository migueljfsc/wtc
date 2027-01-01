package normalize

import (
	"reflect"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

// A change can touch files of several environments and services. The event has room for
// one of each, so the rest is kept as places.
func TestApplyRecordsPlaces(t *testing.T) {
	overlay := func(service, env string) Rule {
		return Rule{Match: RuleMatch{Paths: []string{service + "/overlays/" + env + "/**"}}, Set: RuleSet{Env: env, Cluster: env + "-1", Service: service}}
	}
	engine, err := NewEngine([]Rule{
		overlay("api", "staging"), overlay("api", "prod"), overlay("web", "prod"),
		{Match: RuleMatch{Paths: []string{"api/**"}}, Set: RuleSet{Service: "api"}},
		{Match: RuleMatch{Paths: []string{"web/**"}}, Set: RuleSet{Service: "web"}},
	}, WithOwnerResolver(func(service, _ string) string { return map[string]string{"api": "payments", "web": "shop"}[service] }))
	if err != nil {
		t.Fatal(err)
	}
	place := func(env, service, owner string) model.Place {
		return model.Place{Env: env, Cluster: env + "-1", Service: service, Owner: owner}
	}
	staging, prod, web := place("staging", "api", "payments"), place("prod", "api", "payments"), place("prod", "web", "shop")

	for name, tt := range map[string]struct {
		paths     []string
		truncated bool
		env       string
		want      []model.Place
	}{
		"one environment":        {paths: []string{"api/overlays/prod/a.yaml", "api/overlays/prod/b.yaml"}, env: "prod"},
		"with its base":          {paths: []string{"api/base/a.yaml", "api/overlays/prod/a.yaml", "README.md"}, env: "prod"},
		"nothing the rules know": {paths: []string{"README.md", "go.mod"}},
		"two environments": {paths: []string{"api/overlays/prod/a.yaml", "api/overlays/staging/a.yaml", "api/base/a.yaml"},
			env: "staging", want: []model.Place{prod, staging}},
		"two services": {paths: []string{"api/overlays/staging/a.yaml", "web/overlays/prod/a.yaml", "web/base/a.yaml"},
			env: "staging", want: []model.Place{staging, web}},
		"code of two services": {paths: []string{"api/main.go", "web/main.go"},
			want: []model.Place{{Service: "api", Owner: "payments"}, {Service: "web", Owner: "shop"}}},
		// The rules can't tell the event's environment, but these files are certain.
		"part of a list": {paths: []string{"api/overlays/prod/a.yaml"}, truncated: true, want: []model.Place{prod}},
	} {
		t.Run(name, func(t *testing.T) {
			ev := &model.Event{Title: "t"}
			if err := engine.Apply(ev, Facts{Source: "github", Paths: tt.paths, PathsTruncated: tt.truncated}); err != nil {
				t.Fatal(err)
			}
			if ev.Env != tt.env || !reflect.DeepEqual(ev.Places, tt.want) {
				t.Errorf("env %q and places %+v, want %q and %+v", ev.Env, ev.Places, tt.env, tt.want)
			}
		})
	}
}

// What a normalizer knows holds for every file.
func TestPlacesKeepWhatIsKnown(t *testing.T) {
	engine, err := NewEngine([]Rule{
		{Match: RuleMatch{Paths: []string{"prod/**"}}, Set: RuleSet{Env: "prod", Service: "other"}},
		{Match: RuleMatch{Paths: []string{"dev/**"}}, Set: RuleSet{Env: "dev"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ev := &model.Event{Title: "t", Service: "api"}
	if err := engine.Apply(ev, Facts{Paths: []string{"dev/a", "prod/a"}}); err != nil {
		t.Fatal(err)
	}
	if want := []model.Place{{Env: "dev", Service: "api"}, {Env: "prod", Service: "api"}}; !reflect.DeepEqual(ev.Places, want) {
		t.Errorf("places = %+v, want %+v", ev.Places, want)
	}
}

// One file can hold several environments. It says itself which of them changed, and the
// rules only add what it doesn't name.
func TestPlacesThatFilesName(t *testing.T) {
	rules := []Rule{
		{Match: RuleMatch{Paths: []string{"apps/api/**"}}, Set: RuleSet{Service: "api"}},
		{Match: RuleMatch{Paths: []string{"overlays/dev/**"}}, Set: RuleSet{Env: "dev", Service: "web"}},
		{Match: RuleMatch{Source: "github"}, Set: RuleSet{Env: "main"}},
	}
	says := func(file, env, service string) model.ImageBump {
		return model.ImageBump{File: file, New: "v2", Env: &env, Service: service}
	}
	owners := WithOwnerResolver(func(service, _ string) string { return map[string]string{"api": "payments"}[service] })
	for name, tt := range map[string]struct {
		rules        []Rule
		facts        Facts
		env, service string
		want         []model.Place
	}{
		"one environment": {rules[:2], Facts{Paths: []string{"apps/api/values.yaml"}, ImageBumps: []model.ImageBump{says("apps/api/values.yaml", "prod", "")}},
			"prod", "api", nil},
		"two": {rules[:2], Facts{Paths: []string{"apps/api/values.yaml"}, ImageBumps: []model.ImageBump{says("apps/api/values.yaml", "staging", ""), says("apps/api/values.yaml", "prod", "")}},
			"staging", "api", []model.Place{{Env: "staging", Service: "api", Owner: "payments"}, {Env: "prod", Service: "api", Owner: "payments"}}},
		"next to an overlay": {rules[:2], Facts{Paths: []string{"overlays/dev/k.yaml", "apps/api/values.yaml"}, ImageBumps: []model.ImageBump{says("apps/api/values.yaml", "prod", "")}},
			"prod", "api", []model.Place{{Env: "dev", Service: "web"}, {Env: "prod", Service: "api", Owner: "payments"}}},
		"before what a rule says": {rules, Facts{Source: "github", Paths: []string{"versions.yaml"}, ImageBumps: []model.ImageBump{says("versions.yaml", "prod", "api")}},
			"prod", "api", nil},
		"without rules": {nil, Facts{Paths: []string{"versions.yaml"}, ImageBumps: []model.ImageBump{says("versions.yaml", "prod", "api"), says("versions.yaml", "prod", "web")}},
			"prod", "api", []model.Place{{Env: "prod", Service: "api", Owner: "payments"}, {Env: "prod", Service: "web"}}},
	} {
		t.Run(name, func(t *testing.T) {
			engine, err := NewEngine(tt.rules, owners)
			if err != nil {
				t.Fatal(err)
			}
			ev := &model.Event{Title: "t"}
			if err := engine.Apply(ev, tt.facts); err != nil {
				t.Fatal(err)
			}
			if ev.Env != tt.env || ev.Service != tt.service || !reflect.DeepEqual(ev.Places, tt.want) {
				t.Errorf("%s/%s and %+v, want %s/%s and %+v", ev.Env, ev.Service, ev.Places, tt.env, tt.service, tt.want)
			}

			// wtc explain comes to the same.
			facts, preset, err := DecodeFactsRecord(ev.Facts)
			if err != nil {
				t.Fatal(err)
			}
			traces, err := engine.Explain(facts, preset)
			if err != nil {
				t.Fatal(err)
			}
			for _, tr := range traces {
				if tr.Value != FieldValue(ev, tr.Field) || tr.Field == "env" && tr.Origin != "file" {
					t.Errorf("explained as %+v", tr)
				}
			}
		})
	}
}

// Whether a change is about its environments only can't be told from its places, because a
// base is dropped next to the overlays.
func TestPlacedFiles(t *testing.T) {
	e, err := NewEngine([]Rule{
		{Match: RuleMatch{Paths: []string{"infra/prod/**"}}, Set: RuleSet{Env: "prod"}},
		{Match: RuleMatch{Paths: []string{"infra/staging/**"}}, Set: RuleSet{Env: "staging"}},
		{Match: RuleMatch{Paths: []string{"infra/base/**"}}, Set: RuleSet{Service: "dns"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	prod := "prod"
	for name, c := range map[string]struct {
		f    Facts
		want bool
	}{
		"one environment":         {Facts{Paths: []string{"infra/prod/dns.yaml"}}, true},
		"two":                     {Facts{Paths: []string{"infra/prod/dns.yaml", "infra/staging/dns.yaml"}}, true},
		"next to what is for all": {Facts{Paths: []string{"infra/prod/dns.yaml", "infra/base/dns.yaml"}}, false},
		"next to who knows what":  {Facts{Paths: []string{"infra/prod/dns.yaml", "Makefile"}}, false},
		"next to a text":          {Facts{Paths: []string{"infra/prod/dns.yaml", "README.md"}}, true},
		"only a text":             {Facts{Paths: []string{"README.md"}}, false},
		"there may be more":       {Facts{Paths: []string{"infra/prod/dns.yaml"}, PathsTruncated: true}, false},
		"nobody named the files":  {Facts{}, false},
		// It holds several, and other lines of it can be about any of them.
		"a file that names its env": {Facts{Paths: []string{"versions.yaml"}, ImageBumps: []model.ImageBump{{File: "versions.yaml", New: "1.1.0", Env: &prod}}}, false},
		"next to such a file":       {Facts{Paths: []string{"infra/prod/dns.yaml", "versions.yaml"}, ImageBumps: []model.ImageBump{{File: "versions.yaml", New: "1.1.0", Env: &prod}}}, false},
	} {
		ev := &model.Event{Kind: model.KindMerge}
		if err := e.Apply(ev, c.f); err != nil {
			t.Fatal(err)
		}
		if got := AllPlaced(ev.Facts); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}

	// New rules can change that, even if the event stays as it is.
	ev := model.Event{Kind: model.KindMerge}
	if err := e.Apply(&ev, Facts{Paths: []string{"infra/prod/dns.yaml", "Makefile"}}); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine([]Rule{{Match: RuleMatch{Paths: []string{"**"}}, Set: RuleSet{Env: "prod"}}})
	if err != nil {
		t.Fatal(err)
	}
	if now, changed, err := e.Relabel(ev); err != nil || !changed || !AllPlaced(now.Facts) {
		t.Errorf("changed %v, %s, %v", changed, now.Facts, err)
	}
}
