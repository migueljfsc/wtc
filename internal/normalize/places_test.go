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
