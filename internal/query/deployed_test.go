package query

import (
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

func defaultTags(t *testing.T) *normalize.TagResolver {
	t.Helper()
	tags, err := normalize.NewTagResolver(nil)
	if err != nil {
		t.Fatal(err)
	}
	return tags
}

// named returns the headlines of all deploys by dedup key, with their versions.
func (h history) named(f store.Filter) map[string]string {
	h.t.Helper()
	events, _, err := h.st.ListEvents(h.t.Context(), f)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := NameDeploys(h.t.Context(), h.st, defaultTags(h.t), events); err != nil {
		h.t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range events {
		switch {
		case e.Deployed != nil:
			out[e.DedupKey] = e.Deployed.Version + " | " + e.Headline()
		case e.Kind.Deploys():
			h.t.Errorf("%s has no name", e.DedupKey)
		}
	}
	return out
}

func TestNameDeploys(t *testing.T) {
	o := overlays{newHistory(t)}
	at := func(key, title string, source model.Source, kind model.Kind, version string) func(*model.Event) {
		return func(e *model.Event) {
			e.DedupKey, e.Title, e.Source, e.Kind = key, title, source, kind
			if version != "" {
				e.Artifact, e.Ref = "ghcr.io/acme/api:"+version, ""
			}
		}
	}
	flux := func(key, title string) func(*model.Event) {
		return at(key, "Kustomization prod/api: "+title, model.SourceFlux, model.KindDeploy, "")
	}
	const configured = "Deployment api configured"

	o.pr("1", "List orders", "alice", "aaa1111", 20)
	o.bump("ddd1111", "api", "prod", 19, prodFile+"=100-0000000>101-aaa1111")
	o.deploy("api", "prod", "ddd1111", 18, manifests("ddd1111"), flux("first", "Deployment api created"))
	o.pr("4", "Cache prices", "bob", "bbb2222", 17)
	o.put("Cache prices (#4)", 16.9, model.KindPush, func(e *model.Event) { e.Ref = sha40("bbb2222") })
	o.bump("ddd2222", "api", "prod", 16, prodFile+"=101-aaa1111>102-bbb2222")
	o.deploy("api", "prod", "ddd2222", 15, manifests("ddd2222"), flux("second", configured))
	o.deploy("api", "prod", "", 14, at("undo", "kubectl -n prod rollout undo deployment/api", model.SourceKubectl, model.KindRollback, "101-aaa1111"))
	o.deploy("api", "prod", "ddd2222", 13, manifests("ddd2222"), flux("back", model.PutBack))
	o.pr("7", "Raise the memory limit", "carol", "ccc3333", 12)
	o.deploy("api", "prod", "ccc3333", 11, manifests("ccc3333"), flux("limits", configured))
	o.deploy("api", "prod", "ccc3333", 10.5, manifests("ccc3333"), flux("same", configured))
	o.deploy("api", "prod", "", 10, at("values", "helm upgrade api ./chart -f prod.yaml", model.SourceHelm, model.KindDeploy, "102-bbb2222"))
	o.deploy("api", "prod", "", 9, at("release", "helm upgrade api ./chart --set image.tag=101-aaa1111", model.SourceHelm, model.KindDeploy, "101-aaa1111"))
	o.deploy("api", "prod", "", 8, at("said", "Checkout works again", model.SourceHelm, model.KindDeploy, "102-bbb2222"))
	o.deploy("api", "prod", "eee5555", 7, manifests("eee5555"), flux("unheard", configured))
	o.put("alert", 6, model.KindAlert, func(e *model.Event) { e.Env, e.Service, e.Source = "prod", "api", model.SourceAlertmanager })

	want := map[string]string{
		"first":  "101-aaa1111 | List orders (#1 by alice)",
		"second": "102-bbb2222 | Cache prices (#4 by bob)",
		"undo":   "101-aaa1111 | back to List orders (#1 by alice)",
		// The title says more than the change does.
		"back": "102-bbb2222 | Kustomization prod/api: put its own version back",
		// The same image, so that is not what is new.
		"limits": "102-bbb2222 | Raise the memory limit (#7 by carol)",
		"values": "102-bbb2222 | helm upgrade api ./chart -f prod.yaml",
		// Somebody wrote the title.
		"release": "101-aaa1111 | List orders (#1 by alice)",
		"said":    "102-bbb2222 | Checkout works again",
		"same":    "102-bbb2222 | Kustomization prod/api: " + configured,
		"unheard": "eee5555 | Kustomization prod/api: " + configured,
	}
	got := o.named(store.Filter{})
	for key, w := range want {
		if got[key] != w {
			t.Errorf("%s:\n got %s\nwant %s", key, got[key], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d named, want %d: %v", len(got), len(want), got)
	}
	// What came before isn't on the page.
	if got := o.named(store.Filter{Sources: []string{"helm"}, Query: "prod.yaml"}); got["values"] != want["values"] {
		t.Errorf("alone on the page: %s", got["values"])
	}
}

func TestNameDeploysOnItsCluster(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 20)
	title := func(e *model.Event) { e.Title = "HelmRelease prod/api: UpgradeSucceeded" }
	h.deploy("api", "prod", "aaa1111", 10, onCluster("eu"), title)
	h.deploy("api", "prod", "aaa1111", 9, onCluster("us"), title)
	h.deploy("api", "prod", "aaa1111", 8, onCluster("us"), title, func(e *model.Event) { e.DedupKey = "again" })
	got := h.named(store.Filter{})
	if want := "sha-aaa1111 | HelmRelease prod/api: UpgradeSucceeded"; got["again"] != want {
		t.Errorf("again: %s", got["again"])
	}
	delete(got, "again")
	for key, name := range got {
		if name != "sha-aaa1111 | List orders (#1 by alice)" {
			t.Errorf("%s: %s", key, name)
		}
	}
}
