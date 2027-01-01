package normalize

import (
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

// A rule knows better than the name of a workload, and the word of an alert goes before both.
func TestServiceOfAnAlert(t *testing.T) {
	e, err := NewEngine([]Rule{
		{Match: RuleMatch{Source: "alertmanager", ObjectName: "*-web"}, Set: RuleSet{Service: `{{ trimSuffix .ObjectName "-web" }}`}},
		{Match: RuleMatch{Source: "alertmanager", Event: "Slow*"}, Set: RuleSet{Service: "{{ .Labels.app }}", Env: "{{ .Labels.env }}"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		said                 string
		facts                Facts
		service, env, origin string
	}{
		"the workload":   {"", Facts{ObjectName: "checkout-api"}, "checkout-api", "", "label"},
		"a rule":         {"", Facts{ObjectName: "shop-web"}, "shop", "", "rule"},
		"its own word":   {"checkout", Facts{ObjectName: "shop-web"}, "checkout", "", "normalizer"},
		"any label":      {"", Facts{Event: "SlowRequests", Labels: map[string]string{"app": "checkout", "env": "prod"}}, "checkout", "prod", "rule"},
		"no such label":  {"", Facts{Event: "SlowRequests", ObjectName: "checkout-api", Labels: map[string]string{}}, "checkout-api", "", "label"},
		"nothing at all": {"", Facts{}, "", "", "unmatched"},
	} {
		c.facts.Source = "alertmanager"
		ev := &model.Event{Source: model.SourceAlertmanager, Kind: model.KindAlert, Service: c.said}
		if err := e.Apply(ev, c.facts); err != nil {
			t.Fatal(err)
		}
		if ev.Service != c.service || ev.Env != c.env {
			t.Errorf("%s: service %q, env %q", name, ev.Service, ev.Env)
		}
		f, preset, err := DecodeFactsRecord(ev.Facts)
		if err != nil {
			t.Fatal(err)
		}
		trace, err := e.Explain(f, preset)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range trace {
			if f.Field == "service" && (f.Origin != c.origin || f.Value != c.service) {
				t.Errorf("%s: explained as %+v", name, f)
			}
		}
	}
	// What Flux says is never taken for a service without a rule.
	ev := &model.Event{Source: model.SourceFlux, Kind: model.KindDeploy}
	if err := e.Apply(ev, Facts{Source: "flux", ObjectName: "apps"}); err != nil || ev.Service != "" {
		t.Errorf("flux: service %q, %v", ev.Service, err)
	}
}
