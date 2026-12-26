package enrich

import (
	"fmt"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

var digestA, digestB = "sha256:" + strings.Repeat("a", 64), "sha256:" + strings.Repeat("b", 64)

const shortA, shortB = "sha256:aaaaaaaaaaaa", "sha256:bbbbbbbbbbbb"

// say writes changes as "image old>new", the way the table below wants them.
func say(bumps []ImageBump) string {
	var out []string
	for _, b := range bumps {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s>%s", b.Image, b.Old, b.New)))
	}
	return strings.Join(out, ", ")
}

func TestBuiltInPatterns(t *testing.T) {
	for name, c := range map[string]struct{ diff, want string }{
		"image in a manifest": {`
       containers:
         - name: api
-          image: ghcr.io/acme/api:1.4.0
+          image: "ghcr.io/acme/api:1.4.1"   # {"$imagepolicy": "flux-system:api"}`, "ghcr.io/acme/api 1.4.0>1.4.1"},
		"image as the item's first key": {`
-        - image: localhost:5000/api:1
+        - image: localhost:5000/api:2`, "localhost:5000/api 1>2"},
		"image without a tag":      {"\n+  image: localhost:5000/api", ""},
		"image from a template":    {"\n+  image: \"{{ .Values.image }}:{{ .Values.tag }}\"\n+  tag: ${TAG}", ""},
		"image with a digest":      {"\n-  image: acme/api:1@" + digestA + "\n+  image: acme/api:1@" + digestB, "acme/api 1@" + shortA + ">1@" + shortB},
		"image with only a digest": {"\n+  image: acme/api@" + digestB, "acme/api >" + shortB},
		"tag with a digest":        {"\n-  tag: 1.4.0@" + digestA + "\n+  tag: 1.4.1@" + digestB, "1.4.0@" + shortA + ">1.4.1@" + shortB},
		"tag and digest together": {`
 image:
   repository: acme/api
-  tag: "1"
-  digest: ` + digestA + `
+  tag: "2"
+  digest: ` + digestB, "1@" + shortA + ">2@" + shortB},
		"digest alone, below its tag": {`
 image:
   repository: acme/api
   tag: "1"
-  digest: ` + digestA + `
+  digest: ` + digestB, "acme/api 1@" + shortA + ">1@" + shortB},
		"digest alone, above the name": {`
 images:
-  - digest: ` + digestA + `
+  - digest: ` + digestB + `
     name: api
     newName: ghcr.io/acme/api`, "ghcr.io/acme/api " + shortA + ">" + shortB},
		"digest of the next item": {`
 images:
   - name: acme/web
     newTag: "7"
   - name: acme/api
-    digest: ` + digestA + `
+    digest: ` + digestB, "acme/api " + shortA + ">" + shortB},
		"tag of a nested mapping": {`
 image:
   tag: "1"
   proxy:
+    digest: ` + digestB, ""},
		"tag in another hunk": {"\n   tag: \"1\"\n@@ -40,3 +40,3 @@\n+  digest: " + digestB, ""},
		"not a digest":        {"\n+  digest: weekly", ""},
		"only moved":          {"\n   tag: \"1\"\n+  replicas: 2", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := say(Bumps(File{"k.yaml", strings.TrimPrefix(c.diff, "\n")}, nil)); got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestOwnPatterns(t *testing.T) {
	p, err := NewPatterns([]ImagePattern{
		{Key: "imageTag"},
		{Key: "app.version", Files: []string{"**/*.json", "*.toml"}},
		{Key: "API_VERSION", Files: []string{".env", "**/.env"}},
		{Regex: `release\("(?P<tag>[^"]+)"\)`, Files: []string{"**/*.hcl"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ file, diff, want string }{
		{"k.yaml", "-imageTag: 1\n+imageTag: '2' # why", "1>2"},
		{"k.yaml", "+  - imageTag: ghcr.io/acme/api:2", ">2"},
		{"k.yaml", "+myimageTag: 2\n+imageTagged: 3", ""},
		{"k.yaml", "+imageTag: 2\n+tag: 3", ">2, >3"},
		{"README.md", "+imageTag: 2", ""},
		{"a/b/package.json", "-  \"app.version\": \"1\",\n+  \"app.version\": \"2\",", "1>2"},
		{"x.toml", "+app.version = \"2\"", ">2"},
		{"x.toml", "+appXversion = \"2\"", ""},
		{"deploy/.env", "+export API_VERSION=2", ">2"},
		{"prod/x.hcl", "-  v = release(\"1\")\n+  v = release(\"2\")", "1>2"},
		{"prod/x.hcl", "+  v = release(\"not a tag\")", ""},
	} {
		if got := say(Bumps(File{c.file, c.diff}, p)); got != c.want {
			t.Errorf("%s %q: got %q, want %q", c.file, c.diff, got, c.want)
		}
	}
	for want, bad := range map[string]ImagePattern{
		"image_patterns[0]: needs a key, a regex or a path":           {},
		"image_patterns[0]: has more than one of key, regex and path": {Key: "a", Regex: "(?P<tag>b)"},
		"image_patterns[0]: missing (?P<tag>...)":                     {Regex: "a(b)"},
		"image_patterns[0]: error parsing regexp":                     {Regex: "(?P<tag>"},
		"image_patterns[0]: files[0] is empty":                        {Key: "a", Files: []string{""}},
	} {
		if _, err := NewPatterns([]ImagePattern{bad}); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}

// Manifests name databases and sidecars, too.
func TestPlaceKeepsTheServicesImages(t *testing.T) {
	rules := []normalize.Rule{
		pathRule("**/overlays/prod/**", normalize.RuleSet{Env: "prod"}),
		pathRule("payments/**", normalize.RuleSet{Service: "payments-service"}),
		pathRule("shop/**", normalize.RuleSet{Service: "api"}),
	}
	engine, err := normalize.NewEngine(rules)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		dir, line string
		want      bool
	}{
		{"shop/overlays/prod/", "image: ghcr.io/acme/api:2", true},
		{"shop/overlays/prod/", "image: ghcr.io/acme/shop-api:2", true},
		{"shop/overlays/prod/", "image: ghcr.io/acme/api_server:2", true},
		{"shop/overlays/prod/", "image: ghcr.io/acme/platform:2", true}, // the repo's name
		{"shop/overlays/prod/", "image: ghcr.io/acme/apiary:2", false},
		{"shop/overlays/prod/", "image: postgres:16.2", false},
		{"shop/overlays/prod/", "image: api/proxy:2", false},
		{"payments/overlays/prod/", "image: acme/payments:2", true},
		{"payments/overlays/prod/", "image: acme/service:2", false},
		{"shop/base/", "image: ghcr.io/acme/api:2", false},        // no env
		{"other/overlays/prod/", "image: acme/platform:2", false}, // no service
		{"shop/overlays/prod/", "digest: " + digestB, false},
		{"shop/overlays/prod/", "tag: 16.2", true}, // as ever
	} {
		ef := normalize.EventFacts{
			Event: &model.Event{Source: model.SourceGitHub, Kind: model.KindMerge},
			Facts: normalize.Facts{Source: "github", Repo: "acme/platform"},
		}
		if err := Apply(&ef, Change{Files: []File{{c.dir + "k.yaml", "+" + c.line}}}, nil); err != nil {
			t.Fatal(err)
		}
		if err := Place(normalize.NewEngineHolder(engine), ef); err != nil {
			t.Fatal(err)
		}
		if got := ef.Event.Payload != ""; got != c.want {
			t.Errorf("%s%s: %q", c.dir, c.line, ef.Event.Payload)
		}
	}
}
