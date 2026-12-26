package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/migueljfsc/wtc/internal/normalize"
)

// ReadRules reads only the rules of a config file, or of a values file of the Helm
// chart, which has one under config. The rest can be anything: variables for secrets
// aren't there where somebody edits rules.
func ReadRules(path string) ([]normalize.Rule, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read rules: %w", err)
	}
	var file struct {
		Rules  yaml.Node `yaml:"rules"`
		Config struct {
			Rules yaml.Node `yaml:"rules"`
		} `yaml:"config"`
	}
	if err := yaml.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	node := file.Rules
	if node.IsZero() {
		node = file.Config.Rules
	}
	if node.IsZero() {
		return nil, fmt.Errorf("%s has no list of rules, at the top or under config", path)
	}
	var rules []normalize.Rule
	if err := node.Decode(&rules); err != nil {
		return nil, fmt.Errorf("rules in %s: %w", path, err)
	}
	return rules, nil
}
