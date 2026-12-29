package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A setting that wtc ignores is one that somebody relies on.
func TestLoadRefusesUnknownKeys(t *testing.T) {
	for name, tt := range map[string]struct {
		file string
		want []string // every line after the first; none if it is fine
	}{
		"in the wrong place": {
			"server:\n  listen: ':1'\n  allowed_origins: [x]\n",
			[]string{"line 3: server.allowed_origins; did you mean server.cors.allowed_origins?"},
		},
		"misspelled": {
			"server:\n  lisen: ':1'\nsorces: {}\n",
			[]string{"line 2: server.lisen; did you mean server.listen?", "line 3: sorces; did you mean sources?"},
		},
		"a condition of a notification, which would match everything": {
			"notifications:\n  - match: { env: prod }\n    sink: { type: slack, url: https://x }\n  - match: { serivce: api }\n    sink: { type: slack, url: https://x }\n",
			[]string{"line 4: notifications[1].match.serivce; did you mean notifications[1].match.service?"},
		},
		"a condition of a rule": {
			"rules:\n  - match: { sorce: flux }\n    set: { env: prod }\n",
			[]string{"line 2: rules[0].match.sorce; did you mean rules[0].match.source?"},
		},
		"behind a pointer": {
			"sources:\n  webhooks:\n    - name: x\n      auth: { hmac: { secrt: x } }\n",
			[]string{"line 4: sources.webhooks[0].auth.hmac.secrt; did you mean sources.webhooks[0].auth.hmac.secret?"},
		},
		"like nothing there is": {
			"metrics:\n  frobnicate: 1\n",
			[]string{"line 2: metrics.frobnicate; metrics has listen"},
		},
		"like something in several places": {
			"digest:\n  webhook_secret: x\n",
			[]string{"line 2: digest.webhook_secret; digest has interval, omit_reason, slack_webhook, window"},
		},
		"in a block used twice": {
			"sources:\n  flux: &keys\n    suppression_windw: 1m\n  argocd: *keys\n",
			[]string{"line 3: sources.flux.suppression_windw; did you mean sources.flux.suppression_window?"},
		},
		"merged":      {"sources:\n  flux: &keys { suppression_window: 1m }\n  argocd: { <<: *keys, webhook_secret: x }\n", nil},
		"free names":  {"image_patterns:\n  - key: tag\n    names: { whatever: api }\nsources:\n  webhooks:\n    - name: x\n      auth: { token: x }\n      dedup_key: x\n      facts: { anything: '{{ .x }}' }\n", nil},
		"empty":       {"", nil},
		"only a hint": {"# nothing yet\n", nil},
		"no value":    {"server:\nrules:\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeFile(t, tt.file), false)
			if tt.want == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			head, got, _ := strings.Cut(err.Error(), "\n")
			if !strings.HasSuffix(head, "wtc.yaml has settings that wtc doesn't know:") || got != "  "+strings.Join(tt.want, "\n  ") {
				t.Errorf("got\n%s\nwant\n  %s", err, strings.Join(tt.want, "\n  "))
			}
		})
	}
}

var yamlBlock = regexp.MustCompile("(?ms)^ *```ya?ml\n(.*?)^ *```")

// Whoever copies an example gets settings that exist.
func TestExamplesHaveOnlyKnownKeys(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "deploy/helm/wtc/values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var chart yaml.Node
	if err := yaml.Unmarshal(raw, &chart); err != nil {
		t.Fatal(err)
	}
	checked := 0
	check := func(where, text string) {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(text), &doc); err != nil || len(doc.Content) == 0 {
			return // a template, or something else
		}
		cfg := doc.Content[0]
		if in := valueOf(cfg, "config"); in != nil { // values of the Helm chart
			cfg = in
		} else if !ours(cfg) || hasAll(chart.Content[0], cfg) {
			return
		}
		checked++
		for _, u := range unknownKeys(cfg, reflect.TypeFor[Config]()) {
			t.Errorf("%s: %s", where, u)
		}
	}
	for _, name := range []string{"deploy/compose/wtc.example.yaml", "deploy/helm/wtc/values.yaml", "dev/wtc.yaml"} {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		check(name, string(raw))
	}
	for _, dir := range []string{"README.md", "docs", "ui/README.md"} {
		if err := filepath.WalkDir(filepath.Join(root, dir), func(path string, _ fs.DirEntry, err error) error {
			if err != nil || filepath.Ext(path) != ".md" {
				return err
			}
			raw, err := os.ReadFile(path)
			for _, m := range yamlBlock.FindAllStringSubmatch(string(raw), -1) {
				check(path, m[1])
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if checked < 20 {
		t.Errorf("only %d examples found", checked)
	}
}

func valueOf(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; mapping.Kind == yaml.MappingNode && i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

// hasAll reports whether the values of the Helm chart have every key of an example. It has
// sections called metrics and storage as well.
func hasAll(chart, example *yaml.Node) bool {
	for i := 0; example.Kind == yaml.MappingNode && i+1 < len(example.Content); i += 2 {
		value := valueOf(chart, example.Content[i].Value)
		if value == nil || len(value.Content) > 0 && !hasAll(value, example.Content[i+1]) {
			return false
		}
	}
	return true
}

// ours tells a wtc.yaml from the many other files in the docs.
func ours(doc *yaml.Node) bool {
	if valueOf(doc, "apiVersion") != nil {
		return false
	}
	for _, f := range settings(reflect.TypeFor[Config]()) {
		if valueOf(doc, f.name) != nil {
			return true
		}
	}
	return false
}
