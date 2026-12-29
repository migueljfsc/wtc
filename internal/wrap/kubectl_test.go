package wrap

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/client"
	"github.com/migueljfsc/wtc/internal/ingest/flux"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func TestSniffKubectl(t *testing.T) {
	manual := Sniffed{Source: "kubectl", Kind: "manual"}
	for args, want := range map[string]Sniffed{
		"set image deployment/api api=ghcr.io/acme/api:1.4 -n shop":            {Source: "kubectl", Kind: "deploy", Service: "api", Namespace: "shop", Artifact: "ghcr.io/acme/api:1.4"},
		"--context prod -n shop set image deploy api api=acme/api:1.4":         {Source: "kubectl", Kind: "deploy", Service: "api", Namespace: "shop", Artifact: "acme/api:1.4"},
		"set image deployment.apps/api *=acme/api:1.4 --namespace=shop":        {Source: "kubectl", Kind: "deploy", Service: "api", Namespace: "shop", Artifact: "acme/api:1.4"},
		"set image -nshop --field-manager me cj/report report=acme/report:2":   {Source: "kubectl", Kind: "deploy", Service: "report", Namespace: "shop", Artifact: "acme/report:2"},
		"set image deploy/api envoy=envoyproxy/envoy:v1.32.0 app=acme/api:1.4": {Source: "kubectl", Kind: "deploy", Service: "api", Artifact: "acme/api:1.4"},
		"set image deploy/shop a=acme/web:1 b=acme/worker:2":                   {Source: "kubectl", Kind: "deploy", Service: "shop"},
		"set image deploy/api deploy/web *=acme/all:1.4":                       {Source: "kubectl", Kind: "deploy", Artifact: "acme/all:1.4"},
		"set image deploy/api cj/api *=acme/api:1.4":                           {Source: "kubectl", Kind: "deploy", Service: "api", Artifact: "acme/api:1.4"},
		"set image deploy -l app=api api=acme/api:1.4":                         {Source: "kubectl", Kind: "deploy", Artifact: "acme/api:1.4"},
		"set image -f api.yaml api=acme/api:1.4":                               {Source: "kubectl", Kind: "deploy", Artifact: "acme/api:1.4"},
		"rollout undo deployment/api --to-revision=3 -n shop":                  {Source: "kubectl", Kind: "rollback", Service: "api", Namespace: "shop"},
		"rollout undo --to-revision 3 sts db --warnings-as-errors":             {Source: "kubectl", Kind: "rollback", Service: "db"},
		"rollout undo --dry-run=none -v 6 -- deploy/api":                       {Source: "kubectl", Kind: "rollback", Service: "api"},

		"rollout undo deploy/api --dry-run=server":        manual,
		"set image deploy/api api=acme/api:1.4 --dry-run": manual,
		"set image -f api.yaml api=acme/api:1.4 --local":  manual,
		"set image pod/api-7d9f api=acme/api:1.4":         manual, // until the next pod
		"set image pods --all api=acme/api:1.4":           manual,
		"set image rs api-7d9f api=acme/api:1.4":          manual,
		"set env deploy/api A=b":                          manual,
		"rollout restart deploy/api":                      manual,
		"rollout":                                         manual,
		"apply -f api.yaml":                               manual,
		"-n":                                              manual,
		"":                                                manual,
	} {
		if got := Sniff(append([]string{"/usr/local/bin/kubectl"}, strings.Fields(args)...)); got != want {
			t.Errorf("kubectl %s\n got %+v\nwant %+v", args, got, want)
		}
	}
	if got := Sniff(strings.Fields("kubectl -n shop exec deploy/api -- flyway migrate")); got.Kind != "schema_change" || got.Title != "flyway migrate" || got.Source != "generic" {
		t.Errorf("a migration behind it: %+v", got)
	}
}

// fakeKubectl does what command says, answers what kubectl would afterwards, and writes
// down what it was asked.
func fakeKubectl(t *testing.T, answer, command string) (kubectl string, asked func() string) {
	t.Helper()
	dir := t.TempDir()
	if answer != "" {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "kubectl", answer))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "answer"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kubectl = filepath.Join(dir, "kubectl")
	script := fmt.Sprintf(`#!/bin/sh
case "$1 $2" in
"get "*.fluxcd.io) echo "$*" >> %[1]s/asked; cat %[1]s/flux ;;
get*) echo "$*" >> %[1]s/asked; cat %[1]s/answer ;;
*) %[2]s ;;
esac
`, dir, command)
	if err := os.WriteFile(kubectl, []byte(script), 0o755); err != nil { //nolint:gosec // must be executable
		t.Fatal(err)
	}
	return kubectl, func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "asked")) //nolint:gosec // a file of the test
		return strings.TrimSpace(string(b))
	}
}

func kubectlArgs(kubectl, args string) []string {
	return append([]string{kubectl}, strings.Fields(args)...)
}

func TestKubectlRollback(t *testing.T) {
	c, st := newTestBackend(t)
	kubectl, asked := fakeKubectl(t, "get_deployment.json", "echo 'deployment.apps/api rolled back'")
	code := runWithin(t, 5*time.Second, c, kubectlArgs(kubectl, "rollout undo deploy/api --to-revision=1 --context=prod --token not-a-real-one -o name"))
	ev := onlyEvent(t, st)
	if code != 0 || ev.Kind != model.KindRollback || ev.Source != model.SourceKubectl || ev.Status != model.StatusSucceeded || ev.Service != "api" || ev.Namespace != "shop" {
		t.Errorf("exit code %d, %+v", code, ev)
	}
	if ev.Artifact != "ghcr.io/acme/api:sha-aaaaaaa" {
		t.Errorf("it runs %q", ev.Artifact)
	}
	if want := `"artifacts":["ghcr.io/acme/api:sha-aaaaaaa","docker.io/envoyproxy/envoy:v1.31.0","ghcr.io/acme/setup:1.0.0"]`; !strings.Contains(ev.Payload, want) {
		t.Errorf("payload %s lacks %s", ev.Payload, want)
	}
	for _, secret := range []string{"not-a-real-one", "not-this"} {
		if strings.Contains(ev.Payload+ev.Title, secret) {
			t.Errorf("%s has more than images: %s", ev.Title, ev.Payload)
		}
	}
	if want := "get deployment.apps/api --context=prod --token not-a-real-one -o json"; asked() != want {
		t.Errorf("asked %q, want %q", asked(), want)
	}
}

// Each service gets an entry of its own, or else none of them would be known to run
// something new.
func TestKubectlSeveralObjects(t *testing.T) {
	kubectl, _ := fakeKubectl(t, "get_several.json", `echo 'deployment.apps/api image updated
deployment.apps/web image updated
cronjob.batch/report image updated'`)
	args := kubectlArgs(kubectl, "set image deploy,cronjob --all *=acme/all:1.4 -n shop")
	runs := func(st *store.Store) []string {
		events, _, err := st.ListEvents(t.Context(), store.Filter{Kinds: []string{string(model.KindDeploy)}})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range events {
			if e.Status != model.StatusSucceeded || e.Namespace != "shop" || e.DurationMS == nil || e.Actor != "alice" {
				t.Errorf("%+v", e)
			}
			out = append(out, e.Service+" "+e.Artifact)
		}
		slices.Sort(out)
		return out
	}

	c, st := newTestBackend(t)
	runWithin(t, 5*time.Second, c, args)
	if got, want := runs(st), []string{"api ghcr.io/acme/api:sha-aaaaaaa", "report acme/report:2.0", "web ghcr.io/acme/web:3"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	// Somebody said that they are one service.
	c, st = newTestBackend(t)
	runAs(t, c, Options{Actor: "alice", Env: "prod", Cluster: "prod-us", Service: "web"}, args)
	if got, want := runs(st), []string{"web ghcr.io/acme/web:3"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if ev := onlyEvent(t, st); ev.Cluster != "prod-us" || !slices.Contains(ev.Artifacts(), "acme/report:2.0") {
		t.Errorf("on %q, with %s", ev.Cluster, ev.Payload)
	}
}

func TestKubectlThatChangedNothing(t *testing.T) {
	for name, tt := range map[string]struct{ args, command string }{
		"set to what it is":      {"set image deploy/api api=ghcr.io/acme/api:sha-aaaaaaa", "true"},
		"back to what it is":     {"rollout undo deploy/api --to-revision=3", "echo 'deployment.apps/api skipped rollback (current template already matches revision 3)'"},
		"with a warning as well": {"rollout undo deploy/api", "echo 'deployment.apps/api skipped rollback (current template already matches revision 3)'; echo 'Warning: something' >&2"},
	} {
		t.Run(name, func(t *testing.T) {
			c, st := newTestBackend(t)
			kubectl, asked := fakeKubectl(t, "get_deployment.json", tt.command)
			code := runWithin(t, 5*time.Second, c, kubectlArgs(kubectl, tt.args))
			if listed, _, err := st.ListEvents(t.Context(), store.Filter{}); err != nil || len(listed) > 0 {
				t.Errorf("it is in the log: %+v, %v", listed, err)
			}
			events, _, err := st.ListEvents(t.Context(), store.Filter{Kinds: []string{string(model.KindReconcile)}})
			if err != nil || len(events) != 1 {
				t.Fatal(events, err)
			}
			ev := events[0]
			if code != 0 || ev.Kind != model.KindReconcile || ev.Status != model.StatusSucceeded || !strings.HasSuffix(ev.Title, ": nothing changed") {
				t.Errorf("exit code %d, %+v", code, ev)
			}
			if asked() != "" {
				t.Errorf("asked %q for nothing", asked())
			}
		})
	}
}

func TestKubectlFailures(t *testing.T) {
	for stderr, want := range map[string]string{
		`error: unable to find container named "nope"`:                                                     `unable to find container named "nope"`,
		`Error from server (NotFound): deployments.apps "api" not found`:                                   `Error from server (NotFound): deployments.apps "api" not found`,
		"Warning: resource deployments/api was\nerror: unable to find specified revision 99 in history":    "unable to find specified revision 99 in history",
		"error: unknown flag: --quiet\nSee 'kubectl set image --help' for usage.":                          "unknown flag: --quiet",
		"E1229 09:53:07.480218   89328 memcache.go:381] ...\nThe connection to the server x:1 was refused": "The connection to the server x:1 was refused",
		"Unable to connect to the server: dial tcp: lookup x: no such host":                                "Unable to connect to the server: dial tcp: lookup x: no such host",
		"nobody knows":           "",
		"error: one\nerror: two": "one",
	} {
		c, st := newTestBackend(t)
		kubectl, asked := fakeKubectl(t, "get_deployment.json", "cat >&2 <<'X'\n"+stderr+"\nX\nexit 1")
		code := runWithin(t, 5*time.Second, c, kubectlArgs(kubectl, "set image deploy/api api=acme/api:1.4"))
		ev := onlyEvent(t, st)
		if code != 1 || ev.Status != model.StatusFailed || ev.Kind != model.KindDeploy || ev.Service != "api" || ev.Artifact != "acme/api:1.4" {
			t.Errorf("%s: exit code %d, %+v", stderr, code, ev)
		}
		if got := messageOf(t, ev); got != want {
			t.Errorf("message %q, want %q", got, want)
		}
		if asked() != "" {
			t.Errorf("asked %q, although nothing changed", asked())
		}
	}
}

// Flux puts its own version back at the next reconcile, unless something keeps it from
// that. Whoever does something by hand should know right away.
func TestKubectlOnWhatFluxManages(t *testing.T) {
	const (
		kustomization = `{"kind": "Kustomization", "spec": {"interval": "10m0s"%s}}`
		release       = `{"kind": "HelmRelease", "spec": {"interval": "1h"%s}}`
		byKustomize   = `"labels": {"kustomize.toolkit.fluxcd.io/name": "apps", "kustomize.toolkit.fluxcd.io/namespace": "flux-system"}`
		byHelm        = `"labels": {"helm.toolkit.fluxcd.io/name": "api", "helm.toolkit.fluxcd.io/namespace": "shop"}`
		ignore        = `, "ignore": [{"paths": ["/spec/replicas", "%s"]}]`
		drift         = `, "driftDetection": {"mode": "%s"}`
	)
	suspend := "To keep it until it is in git: flux suspend kustomization apps -n flux-system"
	for name, tt := range map[string]struct {
		metadata, flux string
		managedBy      string
		note           string
	}{
		"nobody":                  {`"labels": {"app": "api"}`, "", "", ""},
		"a Kustomization":         {byKustomize, fmt.Sprintf(kustomization, ""), "Kustomization/flux-system/apps", "Flux will undo this within 10m0s, since Kustomization flux-system/apps manages api. " + suspend},
		"which one can't look at": {byKustomize, "", "Kustomization/flux-system/apps", "Flux will undo this, since Kustomization flux-system/apps manages api. " + suspend},
		"that is suspended":       {byKustomize, fmt.Sprintf(kustomization, `, "suspend": true`), "Kustomization/flux-system/apps", ""},
		"that ignores replicas":   {byKustomize, fmt.Sprintf(kustomization, fmt.Sprintf(ignore, "/spec/template/spec/containers/0/resources")), "Kustomization/flux-system/apps", "Flux will undo this within 10m0s, since Kustomization flux-system/apps manages api. " + suspend},
		"that ignores the image":  {byKustomize, fmt.Sprintf(kustomization, fmt.Sprintf(ignore, "/spec/template/spec/containers/0/image")), "", ""},
		"that ignores the pods":   {byKustomize, fmt.Sprintf(kustomization, fmt.Sprintf(ignore, "/spec/template")), "", ""},
		"turned off for it":       {byKustomize + `, "annotations": {"kustomize.toolkit.fluxcd.io/reconcile": "disabled"}`, fmt.Sprintf(kustomization, ""), "", ""},
		"only to create it":       {byKustomize + `, "annotations": {"kustomize.toolkit.fluxcd.io/ssa": "IfNotPresent"}`, fmt.Sprintf(kustomization, ""), "", ""},
		"a HelmRelease":           {byHelm, fmt.Sprintf(release, ""), "", ""}, // until the next upgrade
		"that only warns":         {byHelm, fmt.Sprintf(release, fmt.Sprintf(drift, "warn")), "", ""},
		"that corrects it":        {byHelm, fmt.Sprintf(release, fmt.Sprintf(drift, "enabled")), "HelmRelease/shop/api", "Flux will undo this within 1h, since HelmRelease shop/api manages api. To keep it until it is in git: flux suspend helmrelease api -n shop"},
		"but not this one":        {byHelm + `, "annotations": {"helm.toolkit.fluxcd.io/driftDetection": "disabled"}`, fmt.Sprintf(release, fmt.Sprintf(drift, "enabled")), "", ""},
		"which nobody can say":    {byHelm, "", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			c, st := newTestBackend(t)
			kubectl, asked := fakeKubectl(t, "", "echo 'deployment.apps/api rolled back'")
			for file, text := range map[string]string{
				"answer": `{"metadata": {"name": "api", "namespace": "shop", ` + tt.metadata + `}, "spec": {"template": {"spec": {"containers": [{"image": "acme/api:1"}]}}}}`,
				"flux":   tt.flux,
			} {
				if err := os.WriteFile(filepath.Join(filepath.Dir(kubectl), file), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var stderr strings.Builder
			if code := Run(t.Context(), c, Options{Env: "prod"}, kubectlArgs(kubectl, "rollout undo deploy/api -n shop --context prod"), io.Discard, &stderr); code != 0 {
				t.Fatalf("exit code %d", code)
			}
			ev := onlyEvent(t, st)
			if got := flux.ManagedBy(ev); got != tt.managedBy || ev.Artifact != "acme/api:1" {
				t.Errorf("managed by %q, want %q; %+v", got, tt.managedBy, ev)
			}
			want := tt.note
			if want != "" {
				want = "wtc wrap: " + want + "\n"
			}
			if stderr.String() != want {
				t.Errorf("said %q, want %q", stderr.String(), want)
			}
			if tt.managedBy == "Kustomization/flux-system/apps" && !strings.HasSuffix(asked(), "\nget kustomizations.kustomize.toolkit.fluxcd.io apps -n shop --context prod -n flux-system -o json") {
				t.Errorf("asked %q", asked())
			}
		})
	}
}

// What Flux 2.10 and Kubernetes 1.35 really say.
func TestKubectlOnCapturedFluxObjects(t *testing.T) {
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "kubectl", name)) //nolint:gosec // a fixture
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	found := workloadsIn(read("get_deployment_of_flux.json"))
	if want := (keeper{"Kustomization", "prod", "api"}); len(found) != 1 || found[0].keeper != want {
		t.Fatalf("%+v is not managed by %s", found, want)
	}
	for name, k := range map[string]keeper{
		"get_kustomization.json": found[0].keeper,
		"get_helmrelease.json":   {"HelmRelease", "prod", "web"},
	} {
		var object struct{ Spec *keeperSpec }
		if err := json.Unmarshal(read(name), &object); err != nil {
			t.Fatal(err)
		}
		if note := k.note(object.Spec, []string{"api"}); !k.undoes(object.Spec) || !strings.HasPrefix(note, "Flux will undo this within 1m, since ") {
			t.Errorf("%s: %q", name, note)
		}
	}
}

// Several workloads of one Kustomization are one thing to know, and one entry for them all
// has what they have in common.
func TestKubectlSeveralThatFluxManages(t *testing.T) {
	const item = `{"metadata": {"name": "%s", "namespace": "shop", "labels": {"kustomize.toolkit.fluxcd.io/name": "%s", "kustomize.toolkit.fluxcd.io/namespace": "shop"}}, "spec": {"containers": [{"image": "acme/%[1]s:1"}]}}`
	for name, tt := range map[string]struct {
		service, other string
		notes          int
		want           []string
	}{
		"of one Kustomization":    {"", "shop", 1, []string{"api Kustomization/shop/shop", "web Kustomization/shop/shop"}},
		"which are one service":   {"shop", "shop", 1, []string{"shop Kustomization/shop/shop"}},
		"of several":              {"", "front", 2, []string{"api Kustomization/shop/shop", "web Kustomization/shop/front"}},
		"of several, one service": {"shop", "front", 2, []string{"shop "}},
	} {
		t.Run(name, func(t *testing.T) {
			c, st := newTestBackend(t)
			kubectl, asked := fakeKubectl(t, "", "echo 'deployment.apps/api rolled back\ndeployment.apps/web rolled back'")
			answer := `{"items": [` + fmt.Sprintf(item, "api", "shop") + "," + fmt.Sprintf(item, "web", tt.other) + `]}`
			if err := os.WriteFile(filepath.Join(filepath.Dir(kubectl), "answer"), []byte(answer), 0o600); err != nil {
				t.Fatal(err)
			}
			var stderr strings.Builder
			Run(t.Context(), c, Options{Env: "prod", Service: tt.service}, kubectlArgs(kubectl, "rollout undo deploy api web -n shop"), io.Discard, &stderr)
			events, _, err := st.ListEvents(t.Context(), store.Filter{})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range events {
				got = append(got, e.Service+" "+flux.ManagedBy(e))
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) || strings.Count(stderr.String(), "Flux will undo this") != tt.notes || strings.Count(asked(), "get kustomizations") != tt.notes {
				t.Errorf("got %q, said %q, asked %q", got, stderr.String(), asked())
			}
		})
	}
}

// Whatever keeps kubectl from answering must not matter to the command.
func TestKubectlThatDoesNotAnswer(t *testing.T) {
	for name, tt := range map[string]struct {
		args, command string
		want          []string
	}{
		"one object":                 {"set image deploy/api api=acme/api:1.4", "echo 'deployment.apps/api image updated'", []string{"api acme/api:1.4"}},
		"found by its label":         {"set image deploy -l app=api app=acme/api:1.4", "echo 'deployment.apps/api image updated'", []string{"api acme/api:1.4"}},
		"another output":             {"set image deploy/api api=acme/api:1.4 -o yaml", "echo 'kind: Deployment'", []string{"api acme/api:1.4"}},
		"several":                    {"rollout undo deploy api web", "echo 'deployment.apps/api rolled back\ndeployment.apps/web rolled back'", []string{"api ", "web "}},
		"several that get one image": {"set image deploy/api deploy/web *=acme/all:1.4", "echo 'deployment.apps/api image updated\ndeployment.apps/web image updated'", []string{"api acme/all:1.4", "web acme/all:1.4"}},
		"several, in another output": {"rollout undo deploy api web -o yaml", "echo 'kind: Deployment'", []string{"api ", "web "}},
		"nobody knows which":         {"set image deploy --all api=acme/api:1.4 -o yaml", "echo 'kind: Deployment'", []string{" acme/api:1.4"}},
	} {
		t.Run(name, func(t *testing.T) {
			c, st := newTestBackend(t)
			kubectl, asked := fakeKubectl(t, "", tt.command)
			code := runWithin(t, 5*time.Second, c, kubectlArgs(kubectl, tt.args+" -n shop"))
			if none := name == "nobody knows which"; none != (asked() == "") {
				t.Errorf("asked %q", asked())
			}
			events, _, err := st.ListEvents(t.Context(), store.Filter{})
			if err != nil || code != 0 {
				t.Fatal(err, code)
			}
			var got []string
			for _, e := range events {
				if e.Status != model.StatusSucceeded || !e.Kind.Deploys() || e.Namespace != "shop" {
					t.Errorf("%+v", e)
				}
				got = append(got, e.Service+" "+e.Artifact)
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestKubectlMainContainer(t *testing.T) {
	const deployment = `{"kind": "Deployment", "metadata": {"name": "storefront", "namespace": "shop"},
		"spec": {"template": {"spec": {"containers": [{"image": "acme/shop:1.4"}, {"image": "envoyproxy/envoy:v1.31.0"}]}}}}`
	w := workloadsIn([]byte(deployment))
	if len(w) != 1 || w[0].name != "storefront" || w[0].namespace != "shop" || w[0].version("storefront") != "acme/shop:1.4" {
		t.Errorf("%+v", w)
	}
	two := workload{name: "api", images: []string{"envoyproxy/envoy:v1.31.0", "acme/api:1.4"}}
	if got := two.version("backend"); got != "acme/api:1.4" {
		t.Errorf("not the one with its name: %s", got)
	}
	two.name = "backend"
	if got := two.version("api"); got != "acme/api:1.4" {
		t.Errorf("not the one with the name of the service: %s", got)
	}
	for _, none := range []string{"", "no JSON", "{}", `{"kind": "List", "items": []}`} {
		if w := workloadsIn([]byte(none)); len(w) != 0 {
			t.Errorf("%s: %+v", none, w)
		}
	}
	// A Deployment and a CronJob of one service.
	const both = `{"kind": "List", "items": [
		{"metadata": {"name": "api"}, "spec": {"containers": [{"image": "acme/api:1"}]}},
		{"metadata": {"name": "api"}, "spec": {"containers": [{"image": "acme/api:1"}, {"image": "acme/job:1"}]}}]}`
	if w := workloadsIn([]byte(both)); len(w) != 1 || !slices.Equal(w[0].images, []string{"acme/api:1", "acme/job:1"}) {
		t.Errorf("%+v", w)
	}
}

// Other commands stay as they are, but one can look for what was done with kubectl.
func TestKubectlByHand(t *testing.T) {
	c, st := newTestBackend(t)
	kubectl, asked := fakeKubectl(t, "", "echo 'deployment.apps/api restarted'")
	runWithin(t, 5*time.Second, c, kubectlArgs(kubectl, "rollout restart deploy/api"))
	if ev := onlyEvent(t, st); ev.Kind != model.KindManual || ev.Source != model.SourceKubectl || ev.Service != "" || asked() != "" {
		t.Errorf("%+v, asked %q", ev, asked())
	}
}

func messageOf(t *testing.T, e model.Event) string {
	t.Helper()
	var said struct{ Message string }
	if err := json.Unmarshal([]byte(e.Payload), &said); err != nil {
		t.Fatal(err)
	}
	return said.Message
}

func runAs(t *testing.T, c *client.Client, opts Options, args []string) {
	t.Helper()
	if code := Run(t.Context(), c, opts, args, io.Discard, io.Discard); code != 0 {
		t.Fatalf("exit code %d", code)
	}
}
