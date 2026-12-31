package query

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// agree checks that all views say the same about where each deploy came from. Every ledger
// in these tests goes through it.
func (h history) agree() {
	// The test's own context has ended by now.
	ctx, tags, until := context.Background(), h.resolver(), pnow.Add(365*24*time.Hour)
	events, err := h.st.HistoryInWindow(ctx, time.Time{}, until, slices.Concat(commitKinds, model.DeployKinds))
	if err != nil {
		h.t.Fatal(err)
	}
	img, err := imagesAmong(ctx, h.st, events, until)
	if err != nil {
		h.t.Fatal(err)
	}
	var deploys []model.Event
	for _, e := range events {
		if e.Kind.Deploys() {
			deploys = append(deploys, e)
		}
	}
	j, err := journeyIn(ctx, h.st, tags, img, events, nil, time.Time{})
	if err != nil {
		h.t.Fatal(err)
	}
	changes := map[string]string{} // by event id
	for _, d := range deploys {
		changes[d.ID] = j.from.of(d)
	}
	p := pending{ctx: ctx, st: h.st, tags: tags, deployed: set{}}
	if err := p.loadCommits(deploys); err != nil {
		h.t.Fatal(err)
	}
	where := map[string]set{}
	for _, d := range deploys {
		change, version := changes[d.ID], p.from.version(d)
		// Where wtc pending has none, the deployed commit can still be a change.
		if short(change) != short(version) && (version != "" || !refsMatch(change, d.Ref)) {
			h.t.Errorf("%s of %s in %s: wtc changes has it under %q, wtc pending under %q", versionOf(d), d.Service, d.Env, change, version)
		}
		if change == "" {
			continue
		}
		if where[change] == nil {
			r, err := Where(ctx, h.st, tags, change, model.Previews{})
			if err != nil {
				h.t.Fatal(err)
			}
			where[change] = set{}
			for _, we := range r.Envs {
				where[change][we.Env] = true
			}
		}
		if !where[change][d.Env] {
			h.t.Errorf("%s of %s in %s: wtc changes has it under %s, which wtc where only finds in %v", versionOf(d), d.Service, d.Env, change, where[change].sorted())
		}
	}

	r, err := Changesets(ctx, h.st, tags, time.Time{}, until, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, c := range r.Changesets {
		w, err := Where(ctx, h.st, tags, c.Sha, model.Previews{})
		if err != nil {
			h.t.Fatal(err)
		}
		envs := func(states map[string]bool) (out []string) {
			for env, there := range states {
				if !there {
					env += " (gone)"
				}
				out = append(out, env)
			}
			slices.Sort(out)
			return out
		}
		board, trace := map[string]bool{}, map[string]bool{}
		for _, s := range c.Stages {
			board[s.Env] = s.RolledBack == nil
		}
		for _, we := range w.Envs {
			if we.Env != "" {
				trace[we.Env] = we.RolledBack == nil || !worked(*we.Applied)
			}
		}
		if a, b := envs(board), envs(trace); !slices.Equal(a, b) {
			h.t.Errorf("%s %q: wtc changes has it in %q, wtc where in %q", short(c.Sha), c.Title, a, b)
		}
	}
}

func (h history) changes() map[string]Changeset {
	h.t.Helper()
	r, err := Changesets(h.t.Context(), h.st, h.resolver(), pnow.Add(-100*24*time.Hour), pnow, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[string]Changeset{}
	for _, c := range r.Changesets {
		out[short(c.Sha)] = c
	}
	return out
}

func TestChangeWithoutANewImage(t *testing.T) {
	h := newHistory(t)
	h.pr("7", "raise the memory limit", "alice", "aaa1111", 9)
	h.deploy("api", "prod", "aaa1111", 8, manifests("aaa1111"))
	c, ok := h.changes()["aaa1111"]
	if !ok || c.Title != "raise the memory limit" || !slices.Equal(c.Envs, []string{"prod"}) {
		t.Errorf("change = %+v", c)
	}
}

func TestChangeOfADeploy(t *testing.T) {
	image := func(name string) func(*model.Event) { return func(e *model.Event) { e.Artifact = name } }
	for name, c := range map[string]struct {
		history func(overlays)
		change  string // of the deploy of api to prod, "" for none
	}{
		"its image is older than the commit, which is about another": {func(o overlays) {
			o.bump("aaa1111", "api", "prod", 9, prodFile+"=1.0>1.1")
			o.promoteAll("bbb2222", "web", "prod", 8, "web/prod=sha-0000000>sha-ccc3333")
			o.applyTo("bbb2222", 7, "api/prod")
		}, "aaa1111"},
		"it names its image, and the commit is about another": {func(o overlays) {
			o.promoteAll("bbb2222", "web", "prod", 8, "web/prod=sha-0000000>sha-ccc3333")
			o.deploy("api", "prod", "bbb2222", 7, manifests("bbb2222"), image("ghcr.io/acme/api:1.1"))
		}, ""},
		"the commit is about another environment": {func(o overlays) {
			o.promoteAll("bbb2222", "api", "staging", 8, "api/staging=sha-0000000>sha-ccc3333")
			o.applyTo("bbb2222", 7, "api/prod")
		}, ""},
		"the service has another name than what was promoted": {func(o overlays) {
			o.promoteAll("bbb2222", "shop", "prod", 8, "shop/prod=sha-0000000>sha-ccc3333")
			o.applyTo("bbb2222", 7, "api/prod")
		}, "ccc3333"},
		"only a promotion elsewhere knows the commit": {func(o overlays) {
			o.promoteAll("bbb2222", "api", "staging", 8, "api/staging=sha-0000000>sha-ccc3333")
			o.deploy("api", "prod", "ccc3333", 7, manifests("ccc3333"), func(e *model.Event) { e.Source = model.SourceHelm })
		}, "ccc3333"},
	} {
		t.Run(name, func(t *testing.T) {
			o := overlays{newHistory(t)}
			c.history(o)
			got := ""
			for sha, change := range o.changes() {
				if slices.Contains(change.Envs, "prod") && slices.Contains(change.Services, "api") {
					got += sha
				}
			}
			if got != c.change {
				t.Errorf("it is under %q, want %q", got, c.change)
			}
		})
	}
}

func TestPendingImagesOfOneCommit(t *testing.T) {
	o := overlays{newHistory(t)}
	o.promoteAll("aaa1111", "api", "staging", 9, "api/staging=1.1>1.2", "api/prod=1.0>1.1")
	o.applyTo("aaa1111", 8, "api/staging", "api/prod")
	if r := o.pending(store.AggScope{}); len(r.Services) != 1 || r.Services[0].Next != "1.2" || r.Services[0].Current != "1.1" {
		t.Errorf("one commit, two images: %+v", r)
	}
}

func TestWhereIsWhatRanFirst(t *testing.T) {
	o := overlays{newHistory(t)}
	o.deploy("api", "prod", "", 11, func(e *model.Event) { e.Source, e.Artifact = model.SourceKubectl, "ghcr.io/acme/api:hotfix" })
	o.commit("ccc3333", 10)
	o.applyTo("ccc3333", 9, "api/prod")
	o.bump("bbb2222", "api", "prod", 5, prodFile+"=sha-aaa1111>sha-ccc4444")
	r, err := Where(t.Context(), o.st, resolver(t), "aaa1111", model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Envs) != 1 || r.Envs[0].Env != "prod" || r.Envs[0].Applied.Ref != sha40("ccc3333") {
		t.Errorf("it ran in prod before the first promotion: %+v, %q", r.Envs, r.Notes)
	}
}
