package query

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// reconcile is a commit that Flux applied without changing anything, or with something
// passed on to objects that report themselves.
func (h history) reconcile(svc, env, sha string, hours float64, passedOn ...string) {
	h.put("flux:"+env+":Kustomization/"+env+"/"+svc+":main@sha1:"+sha, hours, model.KindReconcile, func(e *model.Event) {
		e.Source, e.Service, e.Env, e.Repo, e.Ref = model.SourceFlux, svc, env, "", sha40(sha)
		if len(passedOn) > 0 {
			e.Payload = `{"changes":["` + strings.Join(passedOn, `","`) + `"]}`
		}
	})
}

// stillFails is a commit that didn't repair what an earlier one broke.
func (h history) stillFails(svc, env, sha string, hours float64) {
	h.put("flux:"+env+":Kustomization/"+env+"/"+svc+":main@sha1:"+sha, hours, model.KindReconcile, func(e *model.Event) {
		e.Source, e.Status, e.Service, e.Env, e.Repo, e.Ref = model.SourceFlux, model.StatusFailed, svc, env, "", sha40(sha)
	})
}

func TestWhereItStillFails(t *testing.T) {
	h := newHistory(t)
	h.reconcile("web", "prod", "aaaaaaa", 5)
	h.reconcile("flux-system", "prod", "aaaaaaa", 5, "Kustomization/prod/api configured")
	h.stillFails("api", "prod", "aaaaaaa", 5)
	h.reconcile("api", "dev", "aaaaaaa", 5)
	r, err := Where(t.Context(), h.st, resolver(t), "aaaaaaa", model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Unchanged, []string{"dev"}) || !slices.Equal(r.StillFailing, []StillFailing{{Env: "prod", Object: "Kustomization api"}}) ||
		!slices.Equal(r.Notes, []string{"dev applied this commit, which changed nothing there", "Kustomization api still fails in prod with this commit, for the same reason as before"}) {
		t.Errorf("%+v", r)
	}

	// Somebody else's failure says nothing about a change to web.
	h.deploy("web", "dev", "aaaaaaa", 4.9, manifests("aaaaaaa"))
	if r, err = Where(t.Context(), h.st, resolver(t), "aaaaaaa", model.DefaultPreviews); err != nil || !slices.Equal(r.Unchanged, []string{"prod"}) || r.StillFailing != nil {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestWhereNothingChanged(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "tidy up", "ana", "aaaaaaa", 5)
	h.reconcile("api", "dev", "aaaaaaa", 4.9)
	where := func(ref string) (envs, notes string) {
		t.Helper()
		r, err := Where(t.Context(), h.st, resolver(t), ref, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range r.Envs {
			names = append(names, e.Env)
		}
		return strings.Join(names, " "), strings.Join(slices.DeleteFunc(r.Notes, func(n string) bool { return strings.HasPrefix(n, "no build") }), "; ")
	}
	if envs, notes := where("aaaaaaa"); envs != "" || notes != "dev applied this commit, which changed nothing there" {
		t.Errorf("%q %q", envs, notes)
	}
	h.reconcile("api", "prod", "aaaaaaa", 4.8)
	h.reconcile("web", "prod", "aaaaaaa", 4.8)
	h.deploy("web", "dev", "aaaaaaa", 4.7, manifests("aaaaaaa"))
	if envs, notes := where("aaaaaaa"); envs != "dev" || notes != "prod applied this commit, which changed nothing there" {
		t.Errorf("%q %q", envs, notes)
	}

	// Handed to a HelmRelease that hasn't said anything.
	h.pr("2", "more memory", "ana", "bbbbbbb", 3)
	h.reconcile("api", "dev", "bbbbbbb", 2.9, "HelmRelease/shop/api configured")
	h.reconcile("api", "prod", "bbbbbbb", 2.9)
	h.reconcile("api", "prod", "ddddddd", 2.8) // without a merge
	if envs, notes := where("bbbbbbb"); envs != "" || notes != "prod applied this commit, which changed nothing there; dev handed this commit to HelmRelease api, which reported no change" {
		t.Errorf("%q %q", envs, notes)
	}
	if r, err := Where(t.Context(), h.st, resolver(t), "ddddddd", model.DefaultPreviews); err != nil || !slices.Equal(r.Unchanged, []string{"prod"}) || !slices.Equal(r.Notes, []string{"prod applied this commit, which changed nothing there"}) {
		t.Errorf("%+v, %v", r, err)
	}
	if r, err := Where(t.Context(), h.st, resolver(t), "eeeeeee", model.DefaultPreviews); err != nil || r.Unchanged != nil || !slices.Equal(r.Notes, []string{"nothing is recorded about eeeeeee"}) {
		t.Errorf("%+v, %v", r, err)
	}
}

// A merged promotion that turned out to change nothing has arrived.
func TestOverduePromotionOfNothing(t *testing.T) {
	setup := func() history {
		h := newHistory(t)
		h.deploy("api", "prod", "ccc1111", 100)
		h.promote("api", "prod", "fff1111", "ddd1111", 10)
		return h
	}
	expect(t, setup().overdue(), "not_deployed api")

	h := setup()
	h.reconcile("api", "prod", "fff1111", 9.9)
	expect(t, h.overdue())

	h = setup() // and was overtaken by the next commit
	h.pr("71", "tidy up", "bob", "fff2222", 9.95)
	h.reconcile("api", "prod", "fff2222", 9.9)
	expect(t, h.overdue())

	h = setup()
	h.reconcile("api", "dev", "fff1111", 9.9)
	h.reconcile("web", "prod", "fff1111", 9.9)
	h.reconcile("api", "prod", "eee1111", 9.9) // whatever that is
	expect(t, h.overdue(), "not_deployed api")

	h = setup() // it can't be applied, as nothing could before it
	h.stillFails("api", "prod", "fff1111", 9.9)
	expect(t, h.overdue(), "not_deployed api")

	h = setup() // the HelmRelease has it now, and says nothing
	h.reconcile("api", "prod", "fff1111", 9.9, "HelmRelease/shop/api configured")
	expect(t, h.overdue(), "not_deployed api")
}

// A commit that only concerns dev has nothing to do in prod, which has it as well.
func TestChangesThatChangeNothing(t *testing.T) {
	h := newHistory(t)
	h.put("push", 5, model.KindPush, func(e *model.Event) { e.Ref = sha40("aaaaaaa") })
	h.deploy("proxy", "dev", "aaaaaaa", 4.9, manifests("aaaaaaa"))
	h.reconcile("proxy", "dev", "aaaaaaa", 4.9)
	h.reconcile("proxy", "prod", "aaaaaaa", 4.9)
	h.reconcile("proxy", "stg", "aaaaaaa", 4.9, "HelmRelease/infra/proxy configured")
	h.put("other push", 3, model.KindPush, func(e *model.Event) { e.Ref = sha40("bbbbbbb") })
	h.reconcile("proxy", "prod", "bbbbbbb", 2.9)
	h.put("push to cert", 2, model.KindPush, func(e *model.Event) { e.Ref = sha40("ccccccc") })
	h.deploy("cert", "dev", "ccccccc", 1.9, manifests("ccccccc"))
	h.stillFails("cert", "prod", "ccccccc", 1.9)
	h.reconcile("proxy", "prod", "ccccccc", 1.9)
	h.stillFails("proxy", "stg", "ccccccc", 1.9)
	h.reconcile("cert", "stg", "ccccccc", 1.9)

	r, err := Changesets(t.Context(), h.st, resolver(t), pnow.AddDate(0, 0, -1), pnow, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range r.Changesets {
		got[short(c.Sha)] = strings.Join(c.Envs, " ") + "|" + strings.Join(c.Unchanged, " ")
	}
	if want := map[string]string{"aaaaaaa": "dev|prod", "bbbbbbb": "|prod", "ccccccc": "dev|stg"}; !maps.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
