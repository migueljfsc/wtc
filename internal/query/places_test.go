package query

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// promoteAll merges a pull request whose tags each have a place of their own, given as
// "service/env=old>new". The event has the place of the first rule that matched.
func (o overlays) promoteAll(sha, svc, env string, hours float64, bumps ...string) {
	o.pr("9", "promote "+sha, "bob", sha, hours, func(e *model.Event) {
		e.Service, e.Env = svc, env
		var all []string
		for _, b := range bumps {
			at, tags, _ := strings.Cut(b, "=")
			s, v, _ := strings.Cut(at, "/")
			before, after, _ := strings.Cut(tags, ">")
			service := ""
			if s != "" {
				service = fmt.Sprintf(`,"service":%q`, s)
			}
			all = append(all, fmt.Sprintf(`{"file":"%s/%s/k.yaml","old":%q,"new":%q,"env":%q%s}`, s, v, before, after, v, service))
		}
		e.Payload = `{"image_bumps":[` + strings.Join(all, ",") + `]}`
	})
}

func (o overlays) applyTo(sha string, hours float64, places ...string) {
	for _, p := range places {
		svc, env, _ := strings.Cut(p, "/")
		o.deploy(svc, env, sha, hours, manifests(sha))
	}
}

func (o overlays) running(t *testing.T) map[string]string {
	t.Helper()
	r, err := VersionMatrix(t.Context(), o.st, o.resolver(), []string{"staging", "prod"}, time.Time{}, store.AggScope{}, model.Previews{"pr-*"})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, s := range r.Services {
		for env, c := range s.Cells {
			out[s.Service+"/"+env] = c.Tag
		}
	}
	return out
}

func TestImagesOfOnePullRequest(t *testing.T) {
	all := []string{"api/staging", "api/prod", "web/staging", "web/prod"}
	for name, c := range map[string]struct {
		history func(overlays)
		want    map[string]string
	}{
		"several envs and services": {func(o overlays) {
			o.promoteAll("aaa1111", "api", "staging", 9, "api/staging=1>2", "api/prod=0>1", "web/staging=7>8", "web/prod=6>7")
		}, map[string]string{"api/staging": "2", "api/prod": "1", "web/staging": "8", "web/prod": "7"}},
		"others stay as they were": {func(o overlays) {
			o.promoteAll("ccc3333", "api", "staging", 10, "api/staging=1>2", "api/prod=0>1", "web/staging=7>8", "web/prod=6>7")
			o.promoteAll("aaa1111", "api", "staging", 9, "api/staging=2>3", "web/prod=7>8")
		}, map[string]string{"api/staging": "3", "api/prod": "1", "web/staging": "8", "web/prod": "8"}},
		"what the next one replaced": {func(o overlays) {
			o.commit("aaa1111", 9)
			o.promoteAll("ccc3333", "api", "staging", 8, "api/staging=2>3", "api/prod=1>2")
		}, map[string]string{"api/staging": "2", "api/prod": "1", "web/staging": "", "web/prod": ""}},
		// The file was changed, but couldn't be read or understood.
		"a file that says nothing": {func(o overlays) {
			o.promoteAll("ccc3333", "api", "staging", 10, "api/staging=1>2", "api/prod=0>1", "web/staging=7>8", "web/prod=6>7")
			o.promoteAll("aaa1111", "api", "", 9, "api/=>", "web/prod=>")
		}, map[string]string{"api/staging": "", "api/prod": "", "web/staging": "8", "web/prod": ""}},
		"nor whose it is": {func(o overlays) {
			o.promoteAll("ccc3333", "api", "staging", 10, "api/staging=1>2", "web/prod=6>7")
			o.promoteAll("aaa1111", "", "", 9, "/=>")
		}, map[string]string{"api/staging": "", "api/prod": "", "web/staging": "", "web/prod": ""}},
		"an overlay beats the base": {func(o overlays) {
			o.promoteAll("aaa1111", "api", "prod", 9, "api/=1>2", "api/prod=0>1")
		}, map[string]string{"api/staging": "", "api/prod": "1", "web/staging": "", "web/prod": ""}},
		"the base alone, next to a prod setting": {func(o overlays) {
			o.promoteAll("ccc3333", "api", "prod", 10, "api/staging=1>2", "api/prod=0>1")
			o.promoteAll("aaa1111", "api", "prod", 9, "api/=1>2")
		}, map[string]string{"api/staging": "", "api/prod": "", "web/staging": "", "web/prod": ""}},
		"files without a service have the pull request's": {func(o overlays) {
			o.promoteAll("aaa1111", "api", "staging", 9, "/staging=1>2", "/prod=0>1")
		}, map[string]string{"api/staging": "2", "api/prod": "1", "web/staging": "", "web/prod": ""}},
		"a file nobody claims": {func(o overlays) {
			o.promoteAll("ccc3333", "api", "prod", 10, "web/prod=6>7")
			o.promoteAll("aaa1111", "api", "prod", 9, "api/prod=0>1", "/prod=7>8")
		}, map[string]string{"api/staging": "", "api/prod": "1", "web/staging": "", "web/prod": ""}},
	} {
		t.Run(name, func(t *testing.T) {
			o := overlays{newHistory(t)}
			c.history(o)
			o.applyTo("aaa1111", 7, all...)
			got := o.running(t)
			o.age()
			for _, p := range all {
				if got[p] != c.want[p] {
					t.Errorf("%s runs %q, want %q", p, got[p], c.want[p])
				}
			}
		})
	}
}

// One pull request brings api to staging and prod, and another commit of web to prod.
func onePullRequest(t *testing.T) overlays {
	o := overlays{newHistory(t)}
	o.pr("1", "faster search", "alice", "abc1234", 12, service("api"))
	o.pr("2", "new menu", "carol", "def5678", 11, service("web"))
	o.promoteAll("aaa1111", "api", "staging", 9, "api/staging=x>sha-abc1234", "api/prod=x>1.0.0", "web/staging=x>1.0.0", "web/prod=x>sha-def5678")
	return o
}

func TestWhereOnePullRequestSeveralPlaces(t *testing.T) {
	o := onePullRequest(t)
	o.applyTo("aaa1111", 8, "api/staging", "api/prod", "web/staging", "web/prod")
	for ref, want := range map[string]string{"abc1234": "staging api", "def5678": "prod web"} {
		r, err := Where(t.Context(), o.st, resolver(t), ref, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Envs) != 1 || r.Envs[0].Env+" "+r.Envs[0].Applied.Service != want {
			t.Fatalf("%s: %+v", ref, r.Envs)
		}
		if in := r.Envs[0].Intent; in == nil || !refsMatch(in.Ref, "aaa1111") || len(r.Envs[0].Unknown) > 0 {
			t.Errorf("%s came by %+v, %v", ref, in, r.Envs[0].Unknown)
		}
	}

	// prod gets it with a later commit only.
	o = overlays{newHistory(t)}
	o.promoteAll("aaa1111", "api", "staging", 9, "api/staging=x>sha-abc1234", "api/prod=x>sha-abc1234")
	o.commit("bbb2222", 8.5)
	o.applyTo("aaa1111", 8.9, "api/staging")
	o.applyTo("bbb2222", 8, "api/prod")
	r, err := Where(t.Context(), o.st, resolver(t), "abc1234", model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Envs) != 2 || len(r.Intents) != 1 {
		t.Errorf("%d intents, envs %+v", len(r.Intents), r.Envs)
	}
}

func TestChangesetsOnePullRequestSeveralPlaces(t *testing.T) {
	o := onePullRequest(t)
	o.applyTo("aaa1111", 8, "api/staging", "web/prod")
	r, err := Changesets(t.Context(), o.st, resolver(t), pnow.Add(-48*time.Hour), pnow, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range r.Changesets {
		got[short(c.Sha)] = fmt.Sprint(c.Title, c.Services, c.Envs, c.Events)
	}
	if got["abc1234"] != "faster search[api] [staging] 3" || got["def5678"] != "new menu[web] [prod] 3" {
		t.Errorf("%v", got)
	}

	// The same commit to two environments is one event of the change.
	o = overlays{newHistory(t)}
	o.promoteAll("aaa1111", "api", "staging", 9, "api/staging=x>sha-abc1234", "api/prod=x>sha-abc1234")
	o.applyTo("aaa1111", 8, "api/staging", "api/prod")
	if r, err = Changesets(t.Context(), o.st, resolver(t), pnow.Add(-48*time.Hour), pnow, store.AggScope{}, model.DefaultPreviews); err != nil {
		t.Fatal(err)
	}
	if len(r.Changesets) != 1 || r.Changesets[0].Events != 3 || !slices.Equal(r.Changesets[0].Envs, []string{"prod", "staging"}) {
		t.Errorf("%+v", r.Changesets)
	}
}

// Without a version there is nothing to wait for or to look for.
func TestFileThatSaysNothing(t *testing.T) {
	o := overlays{newHistory(t)}
	o.applyTo("ccc3333", 200, "api/prod")
	o.promoteAll("aaa1111", "api", "prod", 190, "api/prod=>")
	for _, i := range o.overdue() {
		if i.Check == CheckNotDeployed {
			t.Errorf("%+v", i)
		}
	}
	if tags := bumpedTags(`{"image_bumps":[{"file":"a","new":""},{"file":"b","new":"v2"}]}`); !slices.Equal(tags, []string{"v2"}) {
		t.Errorf("tags = %q", tags)
	}
}

func TestOverdueOnePullRequestSeveralPlaces(t *testing.T) {
	o := overlays{newHistory(t)}
	o.applyTo("ccc3333", 200, "api/staging", "api/prod", "web/prod")
	o.promoteAll("aaa1111", "api", "staging", 190, "api/staging=x>sha-abc1234", "api/prod=x>sha-abc1234", "web/prod=x>sha-def5678")
	o.applyTo("aaa1111", 189, "api/staging", "web/prod")
	items := o.overdue()
	expect(t, items, "not_deployed api")
	if items[0].Env != "prod" || items[0].What != "sha-abc1234 to prod" {
		t.Errorf("%+v", items[0])
	}
}

func TestPendingOnePullRequestSeveralPlaces(t *testing.T) {
	o := overlays{newHistory(t)}
	o.pr("1", "faster search", "alice", "abc1234", 12, service("api"))
	o.promoteAll("ccc3333", "api", "staging", 20, "api/staging=x>sha-0000001", "api/prod=x>sha-0000001")
	o.applyTo("ccc3333", 19, "api/staging", "api/prod")
	o.promoteAll("aaa1111", "web", "staging", 9, "web/staging=x>sha-def5678", "api/staging=sha-0000001>sha-abc1234")
	o.applyTo("aaa1111", 8, "api/staging", "api/prod")
	r := o.pending(store.AggScope{})
	if len(r.Services) != 1 || r.Services[0].Service != "api" || !slices.Equal(numbers(r.Services[0]), []string{"#1"}) {
		t.Errorf("%+v", r.Services)
	}
}

// Two tags in one place: either may be the service's.
func TestWhereTwoTagsInOnePlace(t *testing.T) {
	o := overlays{newHistory(t)}
	o.bump("aaa1111", "shop", "prod", 9, "api/prod/k.yaml=x>sha-abc1234", "web/prod/k.yaml=x>sha-def5678")
	o.applyTo("aaa1111", 8, "api/prod")
	for _, ref := range []string{"abc1234", "def5678"} {
		r, err := Where(t.Context(), o.st, resolver(t), ref, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Envs) != 1 || r.Envs[0].Env != "prod" {
			t.Errorf("%s: %+v", ref, r.Envs)
		}
	}
}
