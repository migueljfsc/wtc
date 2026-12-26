package normalize

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"gopkg.in/yaml.v3"
)

// Rule is one ordered entry of the config `rules:` list. It refuses keys it doesn't
// know, as a rule that loses its condition matches everything.
type Rule struct {
	Match RuleMatch `yaml:"match" json:"match"`
	Set   RuleSet   `yaml:"set" json:"set"`
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (r *Rule) UnmarshalYAML(node *yaml.Node) error {
	var in struct {
		Match struct {
			RuleMatch `yaml:",inline"`
			Unknown   map[string]yaml.Node `yaml:",inline"`
		} `yaml:"match"`
		Set struct {
			RuleSet `yaml:",inline"`
			Unknown map[string]yaml.Node `yaml:",inline"`
		} `yaml:"set"`
		Unknown map[string]yaml.Node `yaml:",inline"`
	}
	if err := node.Decode(&in); err != nil {
		return err
	}
	for _, part := range []struct {
		name    string
		unknown map[string]yaml.Node
	}{{"a rule", in.Unknown}, {"a rule's match", in.Match.Unknown}, {"a rule's set", in.Set.Unknown}} {
		if keys := slices.Sorted(maps.Keys(part.unknown)); len(keys) > 0 {
			return fmt.Errorf("line %d: %s has no %q", node.Line, part.name, keys[0])
		}
	}
	*r = Rule{Match: in.Match.RuleMatch, Set: in.Set.RuleSet}
	return nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (r *Rule) UnmarshalJSON(data []byte) error {
	type plain Rule
	var in plain
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return err
	}
	*r = Rule(in)
	return nil
}
