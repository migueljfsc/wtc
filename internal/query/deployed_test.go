package query

import (
	"maps"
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
	if err := NameDeploys(h.t.Context(), h.st, h.resolver(), events); err != nil {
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

// Whoever gives a version to the changes says nothing about them.
func TestNameDeploysOfARelease(t *testing.T) {
	h := newHistory(t)
	deploy := func(name, version string, hours float64, muts ...func(*model.Event)) {
		h.deploy("api", "prod", "", hours, append(muts, func(e *model.Event) {
			e.DedupKey, e.Title, e.Artifact = name, "HelmRelease prod/api: UpgradeSucceeded", "ghcr.io/acme/api:"+version
		})...)
	}
	h.pr("1", "List orders", "ana", "aaa0001", 100)
	h.push("List orders (#1)", "aaa0001", 100)
	h.push("bump: version 0.4.0 → 0.5.0", "aaa0002", 99, after("aaa0001"))
	h.tag("v0.5.0", "aaa0002")
	h.push("bump: prepare 0.6.0-SNAPSHOT [skip ci]", "aaa0003", 98, after("aaa0002"))
	h.push("bump: version 0.5.0 → 0.5.1", "aaa0004", 97, after("aaa0003"))
	h.tag("v0.5.1", "aaa0004")
	deploy("first", "0.5.0", 96)
	deploy("nothing new", "0.5.1", 95)

	h.pr("7", "New menu", "bob", "bbb0001", 60)
	h.push("New menu (#7)", "bbb0001", 60, after("aaa0004"))
	h.push("chore(deploy): api main-bbb0001 to dev", "bbb0002", 59, after("bbb0001"), func(e *model.Event) {
		e.Payload = `{"image_bumps":[{"file":"infrastructure/flux/dev/api.yaml","old":"main-aaa0001","new":"main-bbb0001"}]}`
	})
	h.push("bump: version 0.5.1 → 0.6.0", "bbb0003", 50, after("bbb0002"))
	h.tag("v0.6.0", "bbb0003")
	deploy("second", "0.6.0", 40)

	// Nobody has told of what came before this one.
	h.push("bump: version 0.6.0 → 0.7.0", "ccc0003", 30, after("ccc0002"))
	h.tag("v0.7.0", "ccc0003")
	deploy("third", "0.7.0", 20)

	want := map[string]string{
		"first":       "0.5.0 | List orders (#1 by ana)",
		"nothing new": "0.5.1 | bump: version 0.5.0 → 0.5.1 (aaa0004 by carol)",
		"second":      "0.6.0 | New menu (#7 by bob)",
		"third":       "0.7.0 | bump: version 0.6.0 → 0.7.0 (ccc0003 by carol)",
	}
	got := h.named(store.Filter{})
	for key, w := range want {
		if got[key] != w {
			t.Errorf("%s:\n got %s\nwant %s", key, got[key], w)
		}
	}

	events, _, err := h.st.ListEvents(t.Context(), store.Filter{Kinds: []string{"deploy"}})
	if err == nil {
		err = NameDeploys(t.Context(), h.st, h.resolver(), events)
	}
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]string{}
	for _, e := range events {
		refs[e.DedupKey] = short(e.Deployed.Ref)
	}
	if want := map[string]string{"first": "aaa0001", "nothing new": "aaa0004", "second": "bbb0001", "third": "ccc0003"}; !maps.Equal(refs, want) {
		t.Errorf("commits: %v, want %v", refs, want)
	}
}

// The title of a GitHub deployment only says where it went.
func TestNameDeploysOfGitHub(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 20)
	h.deploy("api", "prod", "aaa1111", 18, func(e *model.Event) {
		e.DedupKey, e.Title, e.Source, e.Artifact = "first", "deploy to production", model.SourceGitHub, ""
		e.Ref, e.Repo = sha40("aaa1111"), "acme/api"
	})
	if got, want := h.named(store.Filter{})["first"], "aaa1111 | List orders (#1 by alice)"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}
