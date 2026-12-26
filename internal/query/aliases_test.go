package query

import (
	"reflect"
	"slices"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// named is a ledger whose events go through rules, as they do when they arrive.
type named struct {
	history
	engine *normalize.Engine
}

func newNamed(t *testing.T, first ...normalize.Rule) named {
	h := named{history: newHistory(t)}
	h.rules(first...)
	return h
}

// rules puts rules in front of the documented ones, for what is stored as well.
func (h *named) rules(first ...normalize.Rule) {
	h.t.Helper()
	repo := normalize.RuleSet{Service: `{{ trimPrefix .Repo "acme/" }}`}
	var err error
	h.engine, err = normalize.NewEngine(append(first,
		normalize.Rule{Match: normalize.RuleMatch{Repo: "acme/fleet", Paths: []string{"apps/shop/**"}}, Set: normalize.RuleSet{Service: "shop"}},
		normalize.Rule{Match: normalize.RuleMatch{Source: "git*"}, Set: repo},
	))
	if err == nil {
		_, err = h.st.Relabel(h.t.Context(), true, h.engine.Relabel)
	}
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *named) event(repo string, kind model.Kind, sha string, hours float64, paths []string, muts ...func(*model.Event)) {
	h.t.Helper()
	h.put(repo+string(kind)+sha, hours, kind, func(e *model.Event) {
		e.Ref, e.Repo = sha40(sha), ""
		for _, m := range muts {
			m(e)
		}
		if err := h.engine.Apply(e, normalize.Facts{Source: string(e.Source), Repo: repo, Paths: paths}); err != nil {
			h.t.Fatal(err)
		}
	})
}

func (h *named) aliases() []store.Alias {
	h.t.Helper()
	got, err := Aliases(h.t.Context(), h.st, resolver(h.t), model.DefaultPreviews)
	if err != nil {
		h.t.Fatal(err)
	}
	return got
}

func (h *named) want(why string, want ...store.Alias) {
	h.t.Helper()
	if got := h.aliases(); len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
		h.t.Errorf("%s:\n got %+v\nwant %+v", why, got, want)
	}
}

func ref(sha string) func(*model.Event) {
	return func(e *model.Event) { e.Ref, e.Artifact = sha40(sha), "" }
}

var shop = store.Alias{Service: "shop", Called: "shop-frontend", Repo: "acme/shop-frontend", Source: "github"}

// A repo's Kustomization has another name than the repo.
func TestAliasByTheManifestsCommit(t *testing.T) {
	h := newNamed(t)
	h.event("acme/shop-frontend", model.KindBuild, "aaa1111", 9, nil)
	h.event("acme/shop-frontend", model.KindMerge, "aaa2222", 8, nil)
	h.event("acme/api", model.KindMerge, "bbb2222", 8, nil)
	h.want("nothing deployed")
	h.deploy("api", "prod", "", 7, ref("bbb2222"))
	h.deploy("cert-manager", "prod", "", 7, ref("ccc3333"))
	h.want("the same name, and a commit that wtc doesn't know")
	h.deploy("shop", "pr-12", "", 7, ref("aaa2222"))
	h.want("a preview can have any name")
	h.deploy("shop", "dev", "", 7, ref("aaa2222"))
	h.deploy("shop", "prod", "", 6, ref("aaa2222"))
	h.want("another name", shop)

	h.rules(normalize.Rule{Match: normalize.RuleMatch{Source: shop.Source, Repo: shop.Repo}, Set: normalize.RuleSet{Service: shop.Service}})
	h.want("with the rule")
}

// The rule was there before, and got lost.
func TestAliasWithoutItsRule(t *testing.T) {
	h := newNamed(t, normalize.Rule{Match: normalize.RuleMatch{Repo: shop.Repo}, Set: normalize.RuleSet{Service: shop.Service}})
	h.event(shop.Repo, model.KindBuild, "aaa1111", 9, nil)
	h.rules()
	h.event(shop.Repo, model.KindMerge, "aaa2222", 8, nil)
	h.deploy("shop", "prod", "", 7, ref("aaa2222"))
	h.want("the rule is gone", shop)
}

// The manifests of everything are in one repo, and the image leads to the app's.
func TestAliasByTheImage(t *testing.T) {
	h := newNamed(t)
	h.event("acme/shop-frontend", model.KindBuild, "aaa1111", 9, nil)
	h.event("acme/fleet", model.KindMerge, "fff1111", 8, []string{"apps/shop/prod/kustomization.yaml"}, func(e *model.Event) {
		e.Env = "prod"
		e.Payload = `{"image_bumps":[{"file":"apps/shop/prod/kustomization.yaml","old":"11-aaa0000","new":"12-aaa1111"}]}`
	})
	h.deploy("shop", "prod", "", 7, ref("fff1111"))
	h.want("by the tag that a merge set", shop)

	h = newNamed(t)
	h.event("acme/shop-frontend", model.KindBuild, "aaa1111", 9, nil)
	h.deploy("shop", "prod", "aaa1111", 7)
	h.want("by the tag of the deploy", shop)
}

func TestNoAlias(t *testing.T) {
	for name, fill := range map[string]func(h *named){
		"a repo that deploys several services": func(h *named) {
			h.event("acme/infra", model.KindMerge, "aaa1111", 9, nil)
			h.deploy("cert-manager", "prod", "", 7, ref("aaa1111"))
			h.deploy("ingress", "prod", "", 7, ref("aaa1111"))
		},
		"a repo whose own name is deployed, too": func(h *named) {
			h.event("acme/shop", model.KindMerge, "aaa1111", 9, nil)
			h.event("acme/shop", model.KindMerge, "aaa2222", 8, nil)
			h.deploy("shop", "prod", "", 7, ref("bbb1111"))
			h.deploy("shop-worker", "prod", "", 7, ref("aaa1111"))
		},
		"a service that has a repo of its name": func(h *named) {
			h.event("acme/shop", model.KindBuild, "aaa1111", 9, nil)
			h.event("acme/infra", model.KindMerge, "bbb1111", 8, nil)
			h.deploy("shop", "prod", "", 7, ref("bbb1111"))
		},
		"a service that has a repo of its name, known by the image": func(h *named) {
			h.event("acme/shop", model.KindBuild, "aaa1111", 9, nil)
			h.event("acme/infra", model.KindMerge, "bbb1111", 8, nil)
			h.deploy("shop", "prod", "aaa1111", 7, func(e *model.Event) { e.Ref = sha40("bbb1111") })
		},
		"a service that has a repo of its name, which doesn't build": func(h *named) {
			h.event("acme/shop", model.KindMerge, "aaa1111", 9, nil)
			h.event("acme/infra", model.KindMerge, "bbb1111", 8, nil)
			h.deploy("shop", "prod", "", 7, ref("bbb1111"))
		},
		"an object for each environment": func(h *named) {
			h.event("acme/shop", model.KindMerge, "aaa1111", 9, nil)
			h.deploy("shop-prod", "prod", "", 7, ref("aaa1111"))
		},
		"rules that don't name the service": func(h *named) {
			h.event("other/shop-frontend", model.KindMerge, "aaa1111", 9, nil, func(e *model.Event) { e.Source = model.SourceGeneric })
			h.deploy("shop", "prod", "", 7, ref("aaa1111"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newNamed(t)
			fill(&h)
			h.want(name)
		})
	}
}

func TestAliasesAreSorted(t *testing.T) {
	h := newNamed(t)
	for i, name := range []string{"web", "cart", "api"} {
		sha := string(rune('a'+i)) + "aa1111"
		h.event("acme/"+name+"-service", model.KindMerge, sha, 9, nil)
		h.deploy(name, "prod", "", 7, ref(sha))
	}
	var got []string
	for _, a := range h.aliases() {
		got = append(got, a.Service)
	}
	if want := []string{"api", "cart", "web"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
