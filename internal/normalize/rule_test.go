package normalize

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Without its condition a rule matches everything, so a mistyped one must not get lost.
func TestARuleRefusesWhatItDoesNotKnow(t *testing.T) {
	want := []Rule{{Match: RuleMatch{Cluster: "eu", Paths: []string{"a/**"}}, Set: RuleSet{Env: "prod"}}}
	for name, read := range map[string]func(string) ([]Rule, error){
		"YAML": func(s string) (r []Rule, err error) { err = yaml.Unmarshal([]byte(s), &r); return },
		"JSON": func(s string) (r []Rule, err error) { err = json.Unmarshal([]byte(s), &r); return },
	} {
		if got, err := read(`[{"match": {"cluster": "eu", "paths": ["a/**"]}, "set": {"env": "prod"}}]`); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
		for text, key := range map[string]string{
			`[{"match": {"clusters": "eu"}, "set": {"env": "prod"}}]`:          "clusters",
			`[{"match": {"cluster": "eu"}, "set": {"environment": "prod"}}]`:   "environment",
			`[{"matches": {"cluster": "eu"}, "set": {"env": "prod"}}]`:         "matches",
			`[{"match": {}, "set": {}}, {"match": {"repos": "x"}, "set": {}}]`: "repos",
		} {
			if _, err := read(text); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s: %s: %v", name, text, err)
			}
		}
	}

	var rules []Rule
	err := yaml.Unmarshal([]byte("- match: { cluster: eu }\n  set: { env: prod }\n- match:\n    clusters: us\n  set: { env: live }\n"), &rules)
	if err == nil || !strings.Contains(err.Error(), `line 3: a rule's match has no "clusters"`) {
		t.Errorf("where it is: %v", err)
	}
	// One condition for several rules.
	if err := yaml.Unmarshal([]byte("- match: &eu { cluster: eu }\n  set: { env: prod }\n- match: { <<: *eu, repo: acme/x }\n  set: { env: x }\n- { match: *eu, set: { env: y } }\n"), &rules); err != nil ||
		rules[1].Match.Cluster != "eu" || rules[1].Match.Repo != "acme/x" || rules[2].Match.Cluster != "eu" {
		t.Errorf("anchors: %+v, %v", rules, err)
	}
}
