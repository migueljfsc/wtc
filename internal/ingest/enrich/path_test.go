package enrich

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// diffOf writes the diff between two texts the way both APIs do, with three lines of
// context around each change.
func diffOf(before, after string) string {
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	if before == "" {
		a = nil
	}
	same := make([][]int, len(a)+1) // longest common rest
	for i := range same {
		same[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				same[i][j] = same[i+1][j+1] + 1
			} else {
				same[i][j] = max(same[i+1][j], same[i][j+1])
			}
		}
	}
	type line struct {
		text       string
		old, after int // lines before it
	}
	var all []line
	for i, j := 0, 0; i < len(a) || j < len(b); {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			all = append(all, line{" " + a[i], i, j})
			i, j = i+1, j+1
		case i < len(a) && (j == len(b) || same[i+1][j] >= same[i][j+1]):
			all = append(all, line{"-" + a[i], i, j})
			i++
		default:
			all = append(all, line{"+" + b[j], i, j})
			j++
		}
	}
	var out []string
	for n := 0; n < len(all); {
		near := func(l int) bool {
			return slices.ContainsFunc(all[max(0, l-3):min(len(all), l+4)], func(l line) bool { return l.text[0] != ' ' })
		}
		if !near(n) {
			n++
			continue
		}
		start, olds, news := n, 0, 0
		var hunk []string
		for ; n < len(all) && near(n); n++ {
			hunk = append(hunk, all[n].text)
			if all[n].text[0] != '+' {
				olds++
			}
			if all[n].text[0] != '-' {
				news++
			}
		}
		from := func(before, count int) int { return before + min(count, 1) }
		out = append(out, fmt.Sprintf("@@ -%d,%d +%d,%d @@", from(all[start].old, olds), olds, from(all[start].after, news), news))
		out = append(out, hunk...)
	}
	return strings.Join(out, "\n")
}

// placed writes changes as "env/service old>new"; a name that isn't known is "?".
func placed(bumps []model.ImageBump) string {
	var out []string
	for _, b := range bumps {
		env := "?"
		if b.Env != nil {
			env = *b.Env
		}
		out = append(out, fmt.Sprintf("%s/%s %s>%s", env, cmp.Or(b.Service, "?"), b.Old, b.New))
	}
	return strings.Join(out, ", ")
}

// bumpsOf is what a merged change of one file says about versions.
func bumpsOf(t *testing.T, patterns []ImagePattern, file, before, after string) (string, error) {
	t.Helper()
	own, err := NewPatterns(patterns)
	if err != nil {
		t.Fatal(err)
	}
	ef := normalize.EventFacts{Event: &model.Event{}}
	err = Apply(&ef, Change{
		Files: []File{{file, diffOf(before, after)}},
		Read:  func(string) ([]byte, error) { return []byte(after), nil },
	}, own)
	return placed(ef.Facts.ImageBumps), err
}

const perEnv = `
defaults:
  replicas: 1
  image:
    repository: ghcr.io/acme/api
staging:
  replicas: 1
  resources:
    cpu: 100m
    memory: 128Mi
  image:
    tag: 1.4.0
production:
  replicas: 3
  resources:
    cpu: 500m
    memory: 512Mi
  image:
    tag: "1.10"
`

func TestPaths(t *testing.T) {
	swap := func(s string, pairs ...string) string { return strings.NewReplacer(pairs...).Replace(s) }
	appSet := `
apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
spec:
  generators:
    - list:
        elements:
          - env: staging
            cluster: eu
            tag: 1.4.0
          - env: prod
            cluster: eu
            tag: 1.3.0
`
	configMap := `
kind: Namespace
---
kind: ConfigMap
data:
  values.yaml: |
    image:
      tag: 1.4.0
`
	releases := `
kind: ConfigMap
metadata: { namespace: shop-prod, name: api }
spec: { values: { image: { tag: x1 } } }
---
kind: HelmRelease
metadata: { namespace: shop-staging, name: api }
spec: { values: { image: { tag: 1.4.0 } } }
---
kind: HelmRelease
metadata: { namespace: shop-prod, name: api }
spec: { values: { image: { tag: 1.3.0 } } }
`
	for name, c := range map[string]struct {
		pattern       ImagePattern
		before, after string
		want          string
	}{
		"an environment per key": {
			ImagePattern{Path: "{env}.image.tag"}, perEnv, swap(perEnv, "1.4.0", "1.5.0"), "staging/? 1.4.0>1.5.0",
		},
		"names of its own": {
			ImagePattern{Path: "{env}.image.tag", Names: map[string]string{"production": "prod"}},
			perEnv, swap(perEnv, "1.4.0", "1.5.0", `"1.10"`, "1.20"), "staging/? 1.4.0>1.5.0, prod/? 1.10>1.20",
		},
		"a key that is no environment": {
			ImagePattern{Path: "{env}.image.tag", Names: map[string]string{"defaults": ""}},
			perEnv, swap(perEnv, "repository: ghcr.io/acme/api", "tag: 1.0.0"), "/? >1.0.0",
		},
		"nothing about versions": {ImagePattern{Path: "{env}.image.tag"}, perEnv, swap(perEnv, "128Mi", "256Mi"), ""},
		"moved, quoted":          {ImagePattern{Path: "{env}.image.tag"}, perEnv, swap(perEnv, "defaults:", "# why\ndefaults:", "1.4.0", "'1.4.0'"), ""},
		"environment and service": {
			ImagePattern{Path: "{env}.{service}"}, "staging:\n  api: 1.4.0\n  web: 2.0.0\nprod:\n  api: 1.3.0\n  web: 2.0.0\n",
			"staging:\n  api: 1.4.0\n  web: 2.1.0\nprod:\n  api: 1.4.0\n  web: 2.0.0\n", "staging/web 2.0.0>2.1.0, prod/api 1.3.0>1.4.0",
		},
		"the service first": {
			ImagePattern{Path: "services.{service}.versions.{env}", Names: map[string]string{"shop-api": "api"}},
			"services:\n  shop-api:\n    versions: { staging: 1.4.0, prod: 1.3.0 }\n", "services:\n  shop-api:\n    versions: { staging: 1.4.0, prod: 1.4.0 }\n",
			"prod/api 1.3.0>1.4.0",
		},
		"a new environment":    {ImagePattern{Path: "{env}"}, "staging: v2\n", "staging: v2\nprod: v2\n", "prod/? >v2"},
		"one that goes":        {ImagePattern{Path: "{env}"}, "staging: v2\nprod: v2\n", "staging: v2\n", ""},
		"a new file":           {ImagePattern{Path: "{env}"}, "", "staging: v2\n", "staging/? >v2"},
		"without a name in it": {ImagePattern{Path: "image.tag"}, "image: { tag: v1 }", "image: { tag: v2 }", "?/? v1>v2"},
		"part of a key":        {ImagePattern{Path: "{env}Tag"}, "prodTag: v1\nTag: v1\nprodTags: v1\n", "prodTag: v2\nTag: v2\nprodTags: v2\n", "prod/? v1>v2"},
		"any key":              {ImagePattern{Path: "{env}.*.tag"}, "prod: { a: { tag: v1 }, b: { tag: v1 } }", "prod: { a: { tag: v1 }, b: { tag: v2 } }", "prod/? v1>v2"},
		"a key with dots":      {ImagePattern{Path: `"api.tag".{env}`}, "api.tag: { prod: v1 }", "api.tag: { prod: v2 }", "prod/? v1>v2"},
		"items of a list": {
			ImagePattern{Path: "spec.generators[].list.elements[env={env}].tag"}, appSet, swap(appSet, "1.3.0", "1.4.0"), "prod/? 1.3.0>1.4.0",
		},
		"another order": {
			ImagePattern{Path: "[env={env},app={service}].tag"},
			"- { env: staging, app: api, tag: v2 }\n- { env: prod, app: api, tag: v1 }\n",
			"- { env: prod, app: api, tag: v2 }\n- { env: staging, app: api, tag: v2 }\n- { env: staging, app: web, tag: v7 }\n",
			"prod/api v1>v2, staging/web >v7",
		},
		"an item with a fixed name": {
			ImagePattern{Path: "{env}.parameters[name=image.tag].value"},
			"prod:\n  parameters:\n    - { name: replicas, value: 1 }\n    - { name: image.tag, value: v1 }\n",
			"prod:\n  parameters:\n    - { name: replicas, value: 2 }\n    - { name: image.tag, value: v2 }\n", "prod/? v1>v2",
		},
		"a name further down": {
			ImagePattern{Path: "items[metadata.name={service}].image"},
			"items: [{ metadata: { name: api }, image: 'acme/api:v1' }]", "items: [{ metadata: { name: api }, image: 'acme/api:v2' }]", "?/api v1>v2",
		},
		"items without a name": {
			ImagePattern{Path: "{env}[].tag"}, "prod: [{ tag: v1 }, { tag: v7 }]", "prod: [{ tag: v0 }, { tag: v2 }, { tag: v7 }]", "prod/? v1>v0, prod/? >v2",
		},
		"YAML in a string, in the second document": {
			ImagePattern{Path: `data."values.yaml".image.tag`}, configMap, swap(configMap, "1.4.0", "1.5.0"), "?/? 1.4.0>1.5.0",
		},
		"manifests in one file": {
			ImagePattern{Path: "[kind=HelmRelease,metadata.namespace=shop-{env},metadata.name={service}].spec.values.image.tag"},
			releases, swap(releases, "tag: 1.3.0", "tag: 1.4.0", "tag: x1", "tag: x2"), "prod/api 1.3.0>1.4.0",
		},
		"anchors": {
			ImagePattern{Path: "{env}.image.tag"},
			"base: &base\n  image: &image { tag: v1 }\nstaging:\n  <<: *base\nprod:\n  <<: [*base]\n  image: { tag: v1 }\ntools:\n  image: *image\n",
			"base: &base\n  image: &image { tag: v2 }\nstaging:\n  <<: *base\nprod:\n  <<: [*base]\n  image: { tag: v1 }\ntools:\n  image: *image\n",
			"base/? v1>v2, staging/? v1>v2, tools/? v1>v2",
		},
		"not a version": {ImagePattern{Path: "{env}.image"}, "prod: { image: { tag: v1 } }\nstaging: { image: null }", "prod: { image: { tag: v2 } }\nstaging: { image: '{{ .tag }}' }", ""},
		"JSON with tabs": {
			ImagePattern{Path: "{env}.api"}, "{\n\t\"prod\": {\n\t\t\"api\": \"1.4.0\"\n\t}\n}\n", "{\n\t\"prod\": {\n\t\t\"api\": \"1.5.0\"\n\t}\n}\n", "prod/? 1.4.0>1.5.0",
		},
	} {
		t.Run(name, func(t *testing.T) {
			c.pattern.Files = []string{"deploy/*"}
			got, err := bumpsOf(t, []ImagePattern{c.pattern}, "deploy/versions", c.before, c.after)
			if got != c.want || err != nil {
				t.Errorf("got  %q, %v\nwant %q", got, err, c.want)
			}
		})
	}
}

// In a file that a path reads, only what paths lead to counts: a sidecar's tag would
// make the environment's own look uncertain.
func TestPathsReplaceTheOtherPatterns(t *testing.T) {
	before := "prod:\n  image:\n    tag: v1\n  sidecar:\n    tag: s1\n"
	after := "prod:\n  image:\n    tag: v2\n  sidecar:\n    tag: s2\n"
	paths := []ImagePattern{{Path: "{env}.image.tag", Files: []string{"values.yaml"}}, {Key: "tag"}}
	if got, err := bumpsOf(t, paths, "values.yaml", before, after); got != "prod/? v1>v2" || err != nil {
		t.Errorf("%q, %v", got, err)
	}
	if got, err := bumpsOf(t, paths, "other.yaml", before, after); got != "?/? v1>v2, ?/? s1>s2" || err != nil {
		t.Errorf("another file: %q, %v", got, err)
	}
}

// What can't be read must not look as if nothing had changed.
func TestUnreadableFiles(t *testing.T) {
	own, err := NewPatterns([]ImagePattern{{Path: "{env}", Files: []string{"*"}}})
	if err != nil {
		t.Fatal(err)
	}
	bomb := "a: &a [x, x, x, x, x, x, x, x, x, x]\n"
	for _, c := range "bcdefgh" {
		bomb += fmt.Sprintf("%c: &%c [%s]\n", c, c, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*%c, ", c-1), 10), ", "))
	}
	deep, err := NewPatterns([]ImagePattern{{Path: "h[][][][][][][][]", Files: []string{"*"}}})
	if err != nil {
		t.Fatal(err)
	}
	tags, err := NewPatterns([]ImagePattern{{Path: "{env}.x", Files: []string{"*"}}})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		own              *Patterns
		file, diff, want string
		read             error
	}{
		"not there":          {own, "", "@@ -1 +1 @@\n-prod: v1\n+prod: v2", "?/? >", errors.New("HTTP 500")},
		"a template":         {own, "{{ if .prod }}\nprod: v2\n{{ end }}", "@@ -2 +2 @@\n-prod: v1\n+prod: v2", "?/? >", nil},
		"a template's tag":   {own, "{{ if .prod }}\ntag: v2\n{{ end }}", "@@ -2 +2 @@\n-tag: v1\n+tag: v2", "?/? v1>v2", nil},
		"another version":    {own, "prod: v3", "@@ -1 +1 @@\n-prod: v1\n+prod: v2", "?/? >", nil},
		"shorter than that":  {own, "prod: v3", "@@ -7 +7 @@\n-prod: v1\n+prod: v2", "?/? >", nil},
		"too large":          {own, "prod: v2\n" + strings.Repeat("#", maxFile), "@@ -1 +1 @@\n-prod: v1\n+prod: v2", "?/? >", nil},
		"built to blow up":   {deep, bomb, "@@ -1,0 +1 @@\n+" + strings.Split(bomb, "\n")[0], "?/? >", nil},
		"merged into itself": {tags, "a: &a\n  <<: *a\nprod: { x: v2 }", "@@ -3 +3 @@\n-prod: { x: v1 }\n+prod: { x: v2 }", "?/? >", nil},
	} {
		t.Run(name, func(t *testing.T) {
			ef := normalize.EventFacts{Event: &model.Event{}}
			err := Apply(&ef, Change{Files: []File{{"k.yaml", c.diff}}, Read: func(string) ([]byte, error) { return []byte(c.file), c.read }}, c.own)
			if got := placed(ef.Facts.ImageBumps); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
			if known := !strings.Contains(c.want, "?/?"); known != (err == nil) {
				t.Errorf("error: %v", err)
			}
			if c.read != nil && !errors.Is(err, c.read) || err != nil && !strings.Contains(err.Error(), "k.yaml") {
				t.Errorf("error: %v", err)
			}
			if again := errors.As(err, new(*ReadError)); again != (c.read != nil) {
				t.Errorf("worth another try: %v", again)
			}
		})
	}
	// A change that only removes lines sets nothing, so the file isn't asked for.
	ef := normalize.EventFacts{Event: &model.Event{}}
	read := func(string) ([]byte, error) { t.Error("read"); return nil, nil }
	if err := Apply(&ef, Change{Files: []File{{"k.yaml", "@@ -1,2 +1 @@\n prod: v1\n-staging: v1"}, {"image.png", ""}}, Read: read}, own); err != nil || ef.Facts.ImageBumps != nil {
		t.Errorf("%+v, %v", ef.Facts.ImageBumps, err)
	}
}

func TestBadPaths(t *testing.T) {
	for path, want := range map[string]string{
		"":                              "needs a key, a regex or a path",
		"a..b":                          "path: empty name",
		"a.":                            "path: empty name",
		".a":                            "path: empty name",
		"a[b=c":                         "path: missing ]",
		"a[b]":                          `path: [b] isn't [], or [key=value] with commas between several`,
		"a[=c]":                         `path: [=c] isn't [], or [key=value] with commas between several`,
		"a[b=c]d":                       `path: a dot is missing before "d"`,
		`"a`:                            `path: missing "`,
		`"a"b`:                          `path: a dot is missing before "b"`,
		"\"\xff\"":                      "path: error parsing regexp: invalid UTF-8: `\xff$`",
		"{stage}.tag":                   "path: {stage} isn't {env} or {service}",
		"{env.tag":                      "path: missing }",
		"{service}-{env}":               "path: only one of {env} and {service} fits into a name, a regex can have both",
		"{env}.{env}":                   "path: {env} is there twice",
		"{env}.a[env={env}]":            "path: {env} is there twice",
		strings.Repeat("a.", 100) + "a": "path: too long",
	} {
		p := ImagePattern{Path: path, Files: []string{"k.yaml"}}
		if _, err := NewPatterns([]ImagePattern{p}); err == nil || err.Error() != "image_patterns[0]: "+want {
			t.Errorf("%q: got  %v\nwant %s", path, err, want)
		}
	}
	for want, bad := range map[string]ImagePattern{
		"needs files, since wtc reads them whole":                                 {Path: "{env}.tag"},
		"has more than one of key, regex and path":                                {Path: "{env}.tag", Key: "tag"},
		"names is for {env} and {service}, or groups with these names in a regex": {Path: "image.tag", Files: []string{"a"}, Names: map[string]string{"a": "b"}},
	} {
		if _, err := NewPatterns([]ImagePattern{bad}); err == nil || !strings.HasPrefix(err.Error(), "image_patterns[0]: "+want) {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}

func TestRegexWithNames(t *testing.T) {
	patterns := []ImagePattern{
		{Regex: `^(?P<env>\w+)_image_tag\s*=\s*"(?P<tag>[^"]+)"`, Files: []string{"*.tfvars"}, Names: map[string]string{"production": "prod"}},
		{Regex: `^(?P<service>[a-z-]+)-(?P<env>[a-z]+): (?P<tag>\S+)$`, Files: []string{"versions.yaml"}},
	}
	for _, c := range []struct{ file, before, after, want string }{
		{"a.tfvars", "staging_image_tag = \"v1\"\nproduction_image_tag = \"v0\"", "staging_image_tag = \"v2\"\nproduction_image_tag = \"v1\"", "staging/? v1>v2, prod/? v0>v1"},
		{"a.tfvars", "staging_image_tag = \"v1\"", "dev_image_tag = \"v3\"\nstaging_image_tag = \"v2\"", "dev/? >v3, staging/? v1>v2"},
		{"versions.yaml", "shop-api-prod: v1", "shop-api-prod: v2", "prod/shop-api v1>v2"},
	} {
		if got, err := bumpsOf(t, patterns, c.file, c.before, c.after); got != c.want || err != nil {
			t.Errorf("%s: got %q, %v, want %q", c.file, got, err, c.want)
		}
	}
}
