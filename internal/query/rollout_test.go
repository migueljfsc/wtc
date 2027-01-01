package query

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// led returns the titles of the deploys that each merge and push led to, by its title.
func (h history) led() map[string][]string {
	h.t.Helper()
	events, _, err := h.st.ListEvents(h.t.Context(), store.Filter{Limit: 100})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := LinkDeploys(h.t.Context(), h.st, h.resolver(), events); err != nil {
		h.t.Fatal(err)
	}
	titles := map[string]string{}
	for _, e := range events {
		titles[e.ID] = e.Title
	}
	out := map[string][]string{}
	for _, e := range events {
		for _, id := range e.Deploys {
			out[e.Title] = append(out[e.Title], titles[id])
		}
	}
	return out
}

func apiIn(env string) func(*model.Event) {
	return func(e *model.Event) { e.Service, e.Env = "api", env }
}

func titled(title string) func(*model.Event) { return func(e *model.Event) { e.Title = title } }

func sets(tag string) func(*model.Event) {
	return func(e *model.Event) { e.Payload = strings.ReplaceAll(bump, "sha-aaa1111", tag) }
}

func applied(commit string) func(*model.Event) {
	return func(e *model.Event) { e.Artifact, e.Ref = "", sha40(commit) }
}

func TestLinkDeploys(t *testing.T) {
	const pr = "PR #7 merged: promote api"
	for name, c := range map[string]struct {
		events func(h history)
		want   []string
	}{
		"by the tag": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"), sets("sha-aaa1111"))
			h.deploy("api", "prod", "aaa1111", 4.9, titled("first"))
			h.deploy("api", "prod", "aaa1111", 4.8, titled("again"))
		}, []string{"first"}},
		"by the commit of the manifests": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"))
			h.deploy("api", "prod", "", 4.9, titled("first"), applied("ccc3333"))
		}, []string{"first"}},
		"one that failed": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"), sets("sha-aaa1111"))
			h.deploy("api", "prod", "aaa1111", 4.9, titled("first"), func(e *model.Event) { e.Status = model.StatusFailed })
		}, []string{"first"}},
		"when the clock of the cluster is behind": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"), sets("sha-aaa1111"))
			h.put("first", 5, model.KindDeploy, func(e *model.Event) {
				e.TS = e.TS.Add(-30 * time.Second)
				e.Service, e.Env, e.Artifact = "api", "prod", "ghcr.io/acme/api:sha-aaa1111"
			})
		}, []string{"first"}},
		"not another version": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"), sets("sha-aaa1111"))
			h.deploy("api", "prod", "bbb2222", 4.9)
		}, nil},
		"not elsewhere": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"), sets("sha-aaa1111"))
			h.deploy("api", "staging", "aaa1111", 4.9)
			h.deploy("web", "prod", "aaa1111", 4.9)
		}, nil},
		"not what ran before": {func(h history) {
			h.deploy("api", "prod", "aaa1111", 6)
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"), sets("sha-aaa1111"))
		}, nil},
		"not days later": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 50, apiIn("prod"), sets("sha-aaa1111"))
			h.deploy("api", "prod", "aaa1111", 5)
		}, nil},
		"not that of an application, which has no environment": {func(h history) {
			h.pr("7", "promote api", "bob", "aaa1111", 5, service("api"))
			h.deploy("api", "", "aaa1111", 4.9, func(e *model.Event) { e.Ref = sha40("aaa1111") })
		}, nil},
		"in every cluster of the environment": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"), sets("sha-aaa1111"))
			h.deploy("api", "prod", "aaa1111", 4.9, titled("eu"), in("eu"))
			h.deploy("api", "prod", "aaa1111", 4.8, titled("us"), in("us"))
			h.deploy("api", "prod", "aaa1111", 4.7, titled("eu again"), in("eu"))
		}, []string{"eu", "us"}},
		"in every place, of a change that sets no image": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("staging"), func(e *model.Event) {
				e.Places = []model.Place{{Env: "staging", Service: "api"}, {Env: "prod", Service: "api"}}
			})
			h.deploy("api", "staging", "", 4.9, titled("staging"), applied("ccc3333"))
			h.deploy("api", "prod", "", 4.8, titled("prod"), applied("ccc3333"))
		}, []string{"staging", "prod"}},
		"by the commit, when Flux calls it something else": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"))
			h.deploy("infra-api", "prod", "", 4.9, titled("first"), applied("ccc3333"))
			h.deploy("infra-dns", "prod", "", 4.8, titled("second"), applied("ccc3333"))
			h.deploy("infra-dns", "prod", "", 4.7, titled("second again"), applied("ccc3333"))
			h.deploy("infra-api", "staging", "", 4.9, titled("elsewhere"), applied("ccc3333"))
			h.deploy("infra-api", "prod", "", 4.6, titled("of another commit"), applied("ddd4444"))
		}, []string{"first", "second"}},
		"by the commit, of a service that nobody knows": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"), service(""))
			h.deploy("infra-api", "prod", "", 4.9, titled("first"), applied("ccc3333"))
		}, []string{"first"}},
		"that of the service, if there is one": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"))
			h.deploy("apps", "prod", "", 4.95, titled("apps"), applied("ccc3333"))
			h.deploy("api", "prod", "", 4.9, titled("first"), applied("ccc3333"))
		}, []string{"first"}},
		"not that of the manifests alone, when it sets an image": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("prod"), sets("sha-aaa1111"))
			h.deploy("apps", "prod", "", 4.9, titled("first"), applied("ccc3333"))
		}, nil},
		"not if it is missing somewhere": {func(h history) {
			h.pr("7", "promote api", "bob", "ccc3333", 5, apiIn("staging"), func(e *model.Event) {
				e.Places = []model.Place{{Env: "staging", Service: "api"}, {Env: "prod", Service: "api"}}
			})
			h.deploy("infra-api", "staging", "", 4.9, titled("staging"), applied("ccc3333"))
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHistory(t)
			c.events(h)
			if got := h.led()[pr]; !slices.Equal(got, c.want) {
				t.Errorf("led to %v, want %v", got, c.want)
			}
		})
	}
}

// Each promotion has a deploy of its own, although the version is the same.
func TestLinkDeploysOfOneVersion(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "to staging", "bob", "1111111", 9, apiIn("staging"), sets("sha-aaa1111"))
	h.deploy("api", "staging", "aaa1111", 8.9, titled("staging"))
	h.pr("2", "to prod", "bob", "2222222", 8.95, apiIn("prod"), sets("sha-aaa1111"))
	h.deploy("api", "prod", "aaa1111", 8, titled("prod"))
	h.pr("3", "web", "bob", "3333333", 8.95, apiIn("prod"), service("web"), sets("sha-aaa1111"))
	h.deploy("web", "prod", "aaa1111", 7.9, titled("web"))
	h.pr("4", "newer", "bob", "4444444", 7, apiIn("prod"), sets("sha-bbb2222"))
	h.deploy("api", "prod", "bbb2222", 6.9, titled("newer"))
	h.pr("5", "back", "bob", "5555555", 6, apiIn("prod"), sets("sha-aaa1111"))
	h.deploy("api", "prod", "aaa1111", 5.9, titled("back"))
	got := h.led()
	for merge, want := range map[string]string{
		"PR #1 merged: to staging": "staging", "PR #2 merged: to prod": "prod", "PR #3 merged: web": "web",
		"PR #4 merged: newer": "newer", "PR #5 merged: back": "back",
	} {
		if !slices.Equal(got[merge], []string{want}) {
			t.Errorf("%s led to %q, want %q", merge, got[merge], want)
		}
	}
}

// One pull request for several services is only done when all of them are deployed.
func TestLinkDeploysOfSeveralServices(t *testing.T) {
	const both = `{"image_bumps":[
		{"file":"overlays/prod/api.yaml","new":"sha-aaa1111","env":"prod","service":"api"},
		{"file":"overlays/prod/web.yaml","new":"sha-bbb2222","env":"prod","service":"web"}]}`
	h := newHistory(t)
	h.pr("7", "promote both", "bob", "ccc3333", 5, func(e *model.Event) { e.Env, e.Payload = "prod", both })
	h.deploy("api", "prod", "aaa1111", 4.9, titled("api"))
	if got := h.led(); len(got) != 0 {
		t.Errorf("led to %v, but web is still missing", got)
	}
	h.deploy("web", "prod", "bbb2222", 4.8, titled("web"))
	if got := h.led()["PR #7 merged: promote both"]; !slices.Equal(got, []string{"api", "web"}) {
		t.Errorf("led to %v, want both", got)
	}
}

// The merge of a promotion and its deploy are one suspect, not two.
func TestBlastNamesAPromotionOnce(t *testing.T) {
	h := newHistory(t)
	h.pr("7", "promote api", "bob", "ccc3333", 1, apiIn("prod"), sets("sha-aaa1111"))
	h.deploy("api", "prod", "aaa1111", 0.9, titled("deployed"))
	h.pr("8", "promote api again", "bob", "ddd4444", 0.5, apiIn("prod"), sets("sha-bbb2222"))
	h.deploy("api", "prod", "bbb2222", 0.1, titled("after the alert"))
	r, err := Blast(t.Context(), h.st, BlastInput{Tags: resolver(t), TS: pnow.Add(-12 * time.Minute), Env: "prod", Service: "api"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range r.Suspects {
		got = append(got, s.Event.Title+" by "+s.Event.Actor)
	}
	if want := []string{"deployed by bob", "PR #8 merged: promote api again by bob"}; !slices.Equal(got, want) {
		t.Errorf("suspects %q, want %q: the second promotion hadn't been deployed yet", got, want)
	}

	h.deploy("api", "staging", "ccc3333", 1.9, titled("elsewhere"))
	r, err = Blast(t.Context(), h.st, BlastInput{Tags: resolver(t), TS: pnow.Add(-48 * time.Minute), Env: "prod", Service: "api", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Suspects) != 2 || r.Suspects[1].Event.Title != "elsewhere" {
		t.Errorf("a merge that is left out must not count towards the limit: %+v", r.Suspects)
	}
}
