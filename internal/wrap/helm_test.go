package wrap

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

var regexpUpdated = regexp.MustCompile(`"updated":"[^"]+"`)

// fakeHelm answers what Helm would after the command, and writes down what it was asked.
// The history is as if the command had only just been run.
func fakeHelm(t *testing.T, history, command string) (helm string, asked func() []string) {
	t.Helper()
	fixture := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "helm", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil { //nolint:gosec // must be executable
			t.Fatal(err)
		}
		return path
	}
	soon := time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	write("history", regexpUpdated.ReplaceAllString(fixture(history), `"updated":"`+soon+`"`))
	write("manifest", fixture("manifest.yaml"))
	helm = write("helm", fmt.Sprintf(`#!/bin/sh
echo "$*" >> %[1]s/asked
case "$*" in
history*) cat %[1]s/history ;;
"get manifest"*) cat %[1]s/manifest ;;
*) %[2]s ;;
esac
`, dir, command))
	return helm, func() []string {
		b, _ := os.ReadFile(filepath.Join(dir, "asked")) //nolint:gosec // a file of the test
		return strings.Split(strings.TrimSpace(string(b)), "\n")[1:]
	}
}

func TestHelmRollback(t *testing.T) {
	c, st := newTestBackend(t)
	helm, asked := fakeHelm(t, "history_rollback.json", "echo 'Rollback was a success! Happy Helming!'")
	code := runWithin(t, 5*time.Second, c, []string{helm, "rollback", "shop", "1", "-n", "lab", "--kube-context=prod", "--kube-token", "not-a-real-one", "--wait"})
	ev := onlyEvent(t, st)
	if code != 0 || ev.Kind != model.KindRollback || ev.Source != model.SourceHelm || ev.Status != model.StatusSucceeded || ev.Service != "shop" || ev.Namespace != "lab" {
		t.Errorf("exit code %d, %+v", code, ev)
	}
	if ev.Artifact != "ghcr.io/acme/api:sha-aaaaaaa" {
		t.Errorf("it runs %q", ev.Artifact)
	}
	for _, want := range []string{`"artifacts":["ghcr.io/acme/api:sha-aaaaaaa","docker.io/envoyproxy/envoy:v1.31.0"]`, `"chart":"shop@1.0.0"`, `"revision":3`} {
		if !strings.Contains(ev.Payload, want) {
			t.Errorf("payload %s lacks %s", ev.Payload, want)
		}
	}
	if strings.Contains(ev.Payload, `"message"`) {
		t.Errorf("a success needs no reason: %s", ev.Payload)
	}
	if strings.Contains(ev.Payload, "not-a-real-one") || strings.Contains(ev.Payload, "not-this") {
		t.Errorf("payload has more than images: %s", ev.Payload)
	}
	want := []string{
		"history shop --max 2 -o json -n lab --kube-context=prod --kube-token not-a-real-one",
		"get manifest shop --revision 3 -n lab --kube-context=prod --kube-token not-a-real-one",
	}
	if got := asked(); !slices.Equal(got, want) {
		t.Errorf("asked %q, want %q", got, want)
	}
}

func TestHelmFailures(t *testing.T) {
	for name, tt := range map[string]struct{ history, artifact, message string }{
		"failed":                     {"history_upgrade_failed.json", "ghcr.io/acme/api:sha-aaaaaaa", `Upgrade "shop" failed: resource Pod/cap/shop-slow not ready`},
		"failed and was rolled back": {"history_rolled_back_on_failure.json", "ghcr.io/acme/api:sha-aaaaaaa", `Upgrade "shop" failed: resource Pod/cap/shop-slow not ready`},
		"failed before it was a try": {"history_installed.json", "shop:sha-bbbbbbb", ""},
	} {
		t.Run(name, func(t *testing.T) {
			c, st := newTestBackend(t)
			helm, _ := fakeHelm(t, tt.history, "exit 1")
			code := runWithin(t, 5*time.Second, c, []string{helm, "upgrade", "shop", "./chart", "--set", "image.tag=sha-bbbbbbb"})
			ev := onlyEvent(t, st)
			if code != 1 || ev.Status != model.StatusFailed || ev.Artifact != tt.artifact {
				t.Errorf("exit code %d, %s with %q", code, ev.Status, ev.Artifact)
			}
			if has := strings.Contains(ev.Payload, `"message":`); has != (tt.message != "") || !strings.Contains(strings.ReplaceAll(ev.Payload, `\"`, `"`), tt.message) {
				t.Errorf("payload %s, want the message %q", ev.Payload, tt.message)
			}
		})
	}
}

// Whatever keeps Helm from answering must not matter to the command.
func TestHelmThatDoesNotAnswer(t *testing.T) {
	for name, tt := range map[string]struct{ args, artifact string }{
		"the tag is known":            {"upgrade api ./chart --set replicas=2,image.tag=1.4", "api:1.4"},
		"the image is known":          {"upgrade api ./chart --set image.repository=ghcr.io/acme/api --set-string image.tag=1.4", "ghcr.io/acme/api:1.4"},
		"only the chart is known":     {"upgrade api repo/chart", "repo/chart"},
		"the chart's version is, too": {"upgrade api oci://example.com/charts/api --version 1.2.3", "api@1.2.3"},
	} {
		t.Run(name, func(t *testing.T) {
			c, st := newTestBackend(t)
			helm := filepath.Join(t.TempDir(), "helm")
			script := "#!/bin/sh\ncase $1 in upgrade) ;; history) echo '[{'; exit 1 ;; *) echo unexpected >&2; exit 1 ;; esac\n"
			if err := os.WriteFile(helm, []byte(script), 0o755); err != nil { //nolint:gosec // must be executable
				t.Fatal(err)
			}
			code := runWithin(t, 5*time.Second, c, append([]string{helm}, strings.Fields(tt.args)...))
			if ev := onlyEvent(t, st); code != 0 || ev.Status != model.StatusSucceeded || ev.Artifact != tt.artifact {
				t.Errorf("exit code %d, %s with %q, want %q", code, ev.Status, ev.Artifact, tt.artifact)
			}
		})
	}
}

// Whoever may not read the manifest still learns the version from the arguments.
func TestHelmWithoutTheManifest(t *testing.T) {
	c, st := newTestBackend(t)
	helm, _ := fakeHelm(t, "history_installed.json", "true")
	if err := os.Remove(filepath.Join(filepath.Dir(helm), "manifest")); err != nil {
		t.Fatal(err)
	}
	code := runWithin(t, 5*time.Second, c, []string{helm, "install", "shop", "./chart", "--set", "image.tag=sha-aaaaaaa"})
	if ev := onlyEvent(t, st); code != 0 || ev.Artifact != "shop:sha-aaaaaaa" || !strings.Contains(ev.Payload, `"chart":"shop@1.0.0"`) {
		t.Errorf("exit code %d, %q, %s", code, ev.Artifact, ev.Payload)
	}
}

func TestImagesOnlyFromWhatRuns(t *testing.T) {
	const manifests = `
kind: ConfigMap
data: {image: "settings:1"}
---
kind: CustomResourceDefinition
spec: {default: {image: "example:1"}}
---
kind: CronJob
spec: {jobTemplate: {spec: {template: {spec: {containers: [{image: "acme/report:2"}, {image: "acme/report:2"}]}}}}}
`
	if got := imagesIn([]byte(manifests)); !slices.Equal(got, []string{"acme/report:2"}) {
		t.Errorf("got %q", got)
	}
}

// An old revision says nothing about this command.
func TestHelmRevisionOfAnotherRun(t *testing.T) {
	start := time.Date(2026, 12, 28, 20, 52, 33, 0, time.UTC)
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "helm", "history_rolled_back_on_failure.json"))
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		start  time.Time
		worked bool
		want   int
	}{
		"rolled back on failure": {start, false, 4},
		"a success":              {start, true, 5},
		"somebody else's":        {start.Add(time.Hour), true, 0},
		"it failed another time": {start.Add(2 * time.Second), false, 0},
	} {
		if r := revisionOf(b, tt.start, tt.worked); r.Revision != tt.want {
			t.Errorf("%s: %+v, want revision %d", name, r, tt.want)
		}
	}
}

func TestOwnImage(t *testing.T) {
	for name, tt := range map[string]struct {
		images, names, tag, want string
	}{
		"the only one":                 {"redis:7", "shop", "", "redis:7"},
		"with the name of the release": {"envoy:1.31 ghcr.io/acme/shop:1.4", "shop", "", "ghcr.io/acme/shop:1.4"},
		"with the name of the chart":   {"envoy:1.31 ghcr.io/acme/api:1.4", "pr-12 api", "", "ghcr.io/acme/api:1.4"},
		"not of its helper":            {"acme/api-migrations:2.0 acme/api:1.4", "api", "", "acme/api:1.4"},
		"with a part of the name":      {"envoy:1.31 acme/shop-api:1.4", "api", "", "acme/shop-api:1.4"},
		"the tag that was set":         {"envoy:1.31 acme/storefront:1.4", "shop", "1.4", "acme/storefront:1.4"},
		"built from a commit":          {"redis:7 acme/web:sha-abc1234 acme/worker:sha-abc1234", "shop", "", "acme/web:sha-abc1234"},
		"built from different ones":    {"acme/web:sha-abc1234 acme/worker:sha-def5678", "shop", "", ""},
		"nothing to go by":             {"redis:7 postgres:16", "shop", "", ""},
		"by digest":                    {"envoy:1.31 acme/shop@sha256:0123456789abcdef", "shop", "", "acme/shop@sha256:0123456789abcdef"},
		"none":                         {"", "shop", "", ""},
	} {
		if got := ownImage(strings.Fields(tt.images), strings.Fields(tt.names), tt.tag); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

func TestImagesIn(t *testing.T) {
	for name, tt := range map[string]struct {
		manifest string
		want     []string
	}{
		"each once, wherever they are": {`
kind: Prometheus
spec: {image: "quay.io/prometheus/prometheus:v3.0"}
---
kind: CronJob
spec: {jobTemplate: {spec: {template: {spec: {initContainers: [{image: a:1}], containers: [{image: b:1}, {image: a:1}]}}}}}
`, []string{"quay.io/prometheus/prometheus:v3.0", "b:1", "a:1"}},
		"not a word that others use": {"kind: Shop\nspec: {image: {repository: a, tag: b}, other: {image: ''}, more: [{image: 'a picture'}]}", nil},
		"what comes before an error": {"kind: Pod\nspec: {containers: [{image: a:1}]}\n---\n{{ oops", []string{"a:1"}},
		"no manifest":                {"", nil},
	} {
		if got := imagesIn([]byte(tt.manifest)); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}
