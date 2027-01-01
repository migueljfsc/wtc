package query

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// fleet is a repo with what runs in every cluster, one directory for each. Flux applies each
// commit of it to everything.
type fleet struct{ named }

func newFleet(t *testing.T) fleet {
	in := func(env string) normalize.Rule {
		return normalize.Rule{Match: normalize.RuleMatch{Paths: []string{"infra/" + env + "/**"}}, Set: normalize.RuleSet{Env: env}}
	}
	return fleet{newNamed(t, in("staging"), in("prod"))}
}

// merge adds a pull request with its files.
func (f fleet) merge(sha, title string, hours float64, files ...string) {
	f.t.Helper()
	f.put("PR #"+sha[3:]+" merged: "+title, hours, model.KindMerge, func(e *model.Event) {
		e.Ref, e.Repo = sha40(sha), ""
		if err := f.engine.Apply(e, normalize.Facts{Source: "github", Repo: "acme/fleet", Paths: files, PathsTruncated: len(files) == 0}); err != nil {
			f.t.Fatal(err)
		}
	})
}

// flux says that a commit got to an object. changes is what it changed there, "" for nothing.
func (f fleet) flux(env, object, sha string, hours float64, changes string, muts ...func(*model.Event)) {
	f.t.Helper()
	kind := model.KindDeploy
	if changes == "" {
		kind = model.KindReconcile
	}
	name := object[strings.LastIndex(object, "/")+1:]
	f.put(strings.Join([]string{object, env, sha}, " "), hours, kind, func(e *model.Event) {
		e.Source, e.Repo, e.Env, e.Cluster, e.Service, e.Ref = model.SourceFlux, "", env, env, name, sha40(sha)
		e.DedupKey = fmt.Sprintf("%smain@sha1:%s:%v", model.Reconciler{Cluster: env, Object: object}.Key(), sha, hours)
		e.Payload = fmt.Sprintf(`{"revision":"main@sha1:%s"}`, sha40(sha))
		if changes != "" {
			e.Payload = fmt.Sprintf(`{"changes":[%q],"revision":"main@sha1:%s"}`, changes, sha40(sha))
		}
		for _, m := range muts {
			m(e)
		}
	})
}

// fetched is for an object whose artifact Flux makes of the repo, and which hears of no commit
// that leaves that as it is.
func fetched(e *model.Event) {
	e.Payload = strings.Replace(e.Payload, `"revision":"main@sha1:`+e.Ref, `"originRevision":"main@sha1:`+e.Ref+`","revision":"latest@sha256:`+e.Ref, 1)
}

func broke(e *model.Event) { e.Status = model.StatusFailed }

const dns, db, apps, configured = "Kustomization/infra/dns", "Kustomization/infra/db", "Kustomization/infra/apps", "ConfigMap/infra/dns configured"

// brought are the numbers of the changes that came with an entry, newest first.
func (f fleet) brought(env, object, sha string) []string {
	f.t.Helper()
	r := f.about(strings.Join([]string{object, env, sha}, " "))
	if r.Brought == nil {
		f.t.Fatalf("nothing is known of %s at %s in %s", object, sha, env)
	}
	return numbers(*r.Brought)
}

// Flux brings every commit of a repo to everything that it applies from there. What a deploy
// brought is only what came since the last one that changed nothing.
func TestADeployBringsWhatChangedSomething(t *testing.T) {
	const a, b, c, d, e = "aaa0001", "aaa0002", "aaa0003", "aaa0004", "aaa0005"
	for name, tt := range map[string]struct {
		said func(f fleet)
		want []string
	}{
		"nobody said anything in between": {func(fleet) {}, []string{"#0005", "#0004", "#0003", "#0002"}},
		"it got them by itself": {func(f fleet) {
			f.flux("prod", dns, b, 39, "")
			f.flux("prod", dns, d, 19, "")
		}, []string{"#0005"}},
		"with the latest at once": {func(f fleet) { f.flux("prod", dns, c, 10.01, "") }, []string{"#0005", "#0004"}},
		// This one gets commits from git, so it would have said that it got them.
		"others got them":                {func(f fleet) { f.flux("prod", db, d, 19, "") }, []string{"#0005", "#0004", "#0003", "#0002"}},
		"others got them in an artifact": {func(f fleet) { f.flux("prod", db, d, 19, "", fetched) }, []string{"#0005", "#0004", "#0003", "#0002"}},
		"in another cluster":             {func(f fleet) { f.flux("staging", dns, d, 19, "") }, []string{"#0005", "#0004", "#0003", "#0002"}},
		"it failed in between": {func(f fleet) {
			f.flux("prod", dns, b, 39, "")
			f.flux("prod", dns, c, 29, "", broke)
		}, []string{"#0005", "#0004", "#0003"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFleet(t)
			for i, sha := range []string{a, b, c, d, e} {
				f.merge(sha, "change "+sha, float64(50-10*i))
			}
			f.flux("prod", dns, a, 49.9, configured)
			tt.said(f)
			f.flux("prod", dns, e, 9.9, configured)
			if got := f.brought("prod", dns, e); !slices.Equal(got, tt.want) {
				t.Errorf("brought %q, want %q", got, tt.want)
			}
		})
	}
}

// An object that gets an artifact hears nothing while that stays the same. What else the
// cluster got tells that, once there was time enough for all of it.
func TestADeployFromAnArtifactBringsWhatChangedSomething(t *testing.T) {
	const a, b, c, d, e = "aaa0001", "aaa0002", "aaa0003", "aaa0004", "aaa0005"
	for name, tt := range map[string]struct {
		said func(f fleet)
		want []string
	}{
		"nobody said anything in between": {func(fleet) {}, []string{"#0005", "#0004", "#0003", "#0002"}},
		"others got them":                 {func(f fleet) { f.flux("prod", db, d, 19, "", fetched) }, []string{"#0005"}},
		"others changed with them":        {func(f fleet) { f.flux("prod", db, d, 19, "Secret/infra/db configured", fetched) }, []string{"#0005"}},
		"just now": {func(f fleet) {
			f.flux("prod", db, c, 19, "", fetched)
			f.flux("prod", db, d, 10, "", fetched)
		}, []string{"#0005", "#0004"}},
		"others got the same": {func(f fleet) {
			f.flux("prod", db, c, 19, "", fetched)
			f.flux("prod", db, e, 12, "", fetched)
		}, []string{"#0005"}},
		"others failed": {func(f fleet) { f.flux("prod", db, d, 19, "", fetched, broke) }, []string{"#0005", "#0004", "#0003", "#0002"}},
		"it failed in between": {func(f fleet) {
			f.flux("prod", db, b, 39, "", fetched)
			f.flux("prod", dns, c, 29, "", fetched, broke)
			f.flux("prod", db, d, 19, "", fetched)
		}, []string{"#0005", "#0004", "#0003"}},
		// It would have said so if it had got another artifact by then.
		"others got them while it failed": {func(f fleet) {
			f.flux("prod", dns, b, 39, "", fetched, broke)
			f.flux("prod", db, c, 29, "", fetched)
			f.flux("prod", dns, b, 25, configured, fetched)
		}, []string{"#0005", "#0004"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFleet(t)
			for i, sha := range []string{a, b, c, d, e} {
				f.merge(sha, "change "+sha, float64(50-10*i))
			}
			f.flux("prod", dns, a, 49.9, configured, fetched)
			tt.said(f)
			f.flux("prod", dns, e, 9.9, configured, fetched)
			if got := f.brought("prod", dns, e); !slices.Equal(got, tt.want) {
				t.Errorf("brought %q, want %q", got, tt.want)
			}
		})
	}
}

func upgraded(chart string) func(*model.Event) {
	return func(e *model.Event) { e.Artifact = e.Service + "@" + chart }
}

// What a HelmRelease gets comes with the Kustomization that applies it, which can have another
// name. An upgrade can take longer than the next commits.
func TestAHelmReleaseBringsWhatChangedIt(t *testing.T) {
	const cache = "HelmRelease/infra/cache"
	f := newFleet(t)
	if err := f.st.SaveRelease(t.Context(), model.Release{Cluster: "prod", Namespace: "infra", Name: "cache", Kustomization: "infra/apps"}); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		f.merge(fmt.Sprintf("aaa000%d", i+1), "change", 60-10*float64(i))
	}
	f.flux("prod", apps, "aaa0001", 59.9, cache+" configured")
	f.flux("prod", cache, "aaa0001", 59.8, "upgraded", upgraded("1.0.0"))
	f.flux("prod", apps, "aaa0002", 49.9, "")
	f.flux("prod", apps, "aaa0003", 39.9, "Deployment/infra/other configured")
	f.flux("prod", apps, "aaa0004", 29.9, cache+" configured")
	f.flux("prod", apps, "aaa0005", 19.9, "")
	f.flux("prod", cache, "aaa0004", 15, "upgraded", upgraded("1.1.0"))
	if got := f.brought("prod", cache, "aaa0004"); !slices.Equal(got, []string{"#0004"}) {
		t.Errorf("brought %q", got)
	}
}

// Files that belong to other environments tell as much, whatever applies them.
func TestChangesToOtherEnvironments(t *testing.T) {
	f := newFleet(t)
	f.merge("aaa0001", "first", 50)
	f.merge("aaa0002", "only staging", 40, "infra/staging/dns.yaml", "README.md")
	f.merge("aaa0003", "both", 30, "infra/staging/dns.yaml", "infra/prod/dns.yaml")
	f.merge("aaa0004", "the base", 25, "infra/staging/dns.yaml", "infra/base/dns.yaml")
	f.merge("aaa0005", "who knows", 20)
	argo := func(e *model.Event) { e.Source = model.SourceArgoCD }
	f.flux("staging", dns, "aaa0001", 49, configured, argo)
	f.flux("prod", dns, "aaa0001", 49, configured, argo)
	f.flux("prod", dns, "aaa0005", 19, configured, argo)
	if got := f.brought("prod", dns, "aaa0005"); !slices.Equal(got, []string{"#0005", "#0004", "#0003"}) {
		t.Errorf("brought %q", got)
	}
}

// states says for each service what wtc pending, wtc diff and the matrix make of two
// environments, and fails where they contradict each other.
func (f fleet) states() map[string]string {
	f.t.Helper()
	out := map[string]string{}
	r := f.pending(store.AggScope{})
	for _, s := range r.Services {
		out[s.Service] = strings.Join(numbers(s), " ")
	}
	for _, s := range r.SameManifests {
		out[s] = "same"
	}
	d, err := Diff(f.t.Context(), f.st, f.resolver(), "staging", "prod", time.Time{}, store.AggScope{})
	if err != nil {
		f.t.Fatal(err)
	}
	for _, row := range d.Rows {
		if same := out[row.Service] == "same"; row.InSync != same || row.Unsure() != same {
			f.t.Errorf("%s is %q for wtc pending, and wtc diff says in sync: %v", row.Service, out[row.Service], row.InSync)
		}
	}
	m, err := VersionMatrix(f.t.Context(), f.st, f.resolver(), []string{"staging", "prod"}, time.Time{}, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, row := range m.Services {
		if a, b := row.Cells["staging"], row.Cells["prod"]; (cellVersion(a) == cellVersion(b)) != (out[row.Service] == "same") {
			f.t.Errorf("%s is %q for wtc pending, and %q and %q in the matrix", row.Service, out[row.Service], cellVersion(a), cellVersion(b))
		}
	}
	return out
}

func cellVersion(c MatrixCell) string { return cmp.Or(c.Tag, c.Manifests, c.Artifact, c.Ref) }

func (f fleet) expectStates(why string, want map[string]string) {
	f.t.Helper()
	got := f.states()
	for service, state := range want {
		if got[service] != state {
			f.t.Errorf("%s: %s is %q, want %q", why, service, got[service], state)
		}
	}
}

// Environments are mostly on different commits of the manifests, since each has the one that
// last changed something there. Only what hasn't got to the other yet is a difference.
func TestWhatWaitsInTheManifests(t *testing.T) {
	steps := []struct {
		why  string
		do   func(f fleet)
		want string
	}{
		{"same commit", func(f fleet) {
			f.merge("aaa0001", "first", 50)
			f.merge("aaa0002", "second", 40)
			f.merge("aaa0003", "third", 30)
			f.flux("staging", dns, "aaa0001", 49, configured)
			f.flux("prod", dns, "aaa0001", 48, configured)
		}, "same"},
		{"prod has still to get it", func(f fleet) { f.flux("staging", dns, "aaa0002", 39, configured) }, "#0002"},
		{"it changed nothing in prod", func(f fleet) { f.flux("prod", dns, "aaa0002", 38, "") }, "same"},
		{"staging lags behind", func(f fleet) { f.flux("prod", dns, "aaa0003", 29, configured) }, "#0003"},
		{"it changed nothing in staging", func(f fleet) { f.flux("staging", dns, "aaa0003", 28, "") }, "same"},
		// What waits in staging only is no difference if it isn't meant for prod.
		{"only for staging", func(f fleet) {
			f.merge("aaa0004", "only staging", 20, "infra/staging/dns.yaml")
			f.flux("staging", dns, "aaa0004", 19, configured)
		}, "same"},
		{"it broke staging", func(f fleet) {
			f.merge("aaa0005", "for both", 10)
			f.flux("staging", dns, "aaa0005", 9, configured, broke)
		}, "same"},
		{"repaired", func(f fleet) { f.flux("staging", dns, "aaa0005", 8, configured) }, "#0005"},
		{"only for prod", func(f fleet) {
			f.flux("prod", dns, "aaa0005", 7, configured)
			f.merge("aaa0006", "only prod", 6, "infra/prod/dns.yaml")
			f.flux("prod", dns, "aaa0006", 5, configured)
		}, "same"},
	}
	for n, last := range steps {
		t.Run(last.why, func(t *testing.T) {
			f := newFleet(t)
			for _, step := range steps[:n+1] {
				step.do(f)
			}
			f.expectStates(last.why, map[string]string{"dns": last.want})
			f.age()
		})
	}
}

// An object that gets an artifact never hears of what left that as it is.
func TestWhatOthersGotDoesNotWait(t *testing.T) {
	f := newFleet(t)
	f.merge("aaa0001", "first", 50)
	f.merge("aaa0002", "second", 40)
	for _, env := range []string{"staging", "prod"} {
		f.flux(env, dns, "aaa0001", 49, configured, fetched)
	}
	f.flux("staging", dns, "aaa0002", 39, configured, fetched)
	f.expectStates("nobody in prod has it", map[string]string{"dns": "#0002"})
	f.flux("prod", db, "aaa0002", 38, "", fetched)
	f.expectStates("others have it", map[string]string{"dns": "same"})
	for hours, want := range map[float64]bool{37.9: false, 37: true} {
		r, err := Diff(t.Context(), f.st, f.resolver(), "staging", "prod", pnow.Add(-time.Duration(hours*float64(time.Hour))), store.AggScope{})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(r.Rows, func(row DiffRow) bool { return row.Service == "dns" })
		if i < 0 || r.Rows[i].InSync != want {
			t.Errorf("%v hours ago: %+v", hours, r.Rows)
		}
	}
	f.age()
}

// A handoff lists what changed something since the beginning, whichever deploy brought it.
func TestHandoffListsWhatChangedSomething(t *testing.T) {
	f := newFleet(t)
	for i := range 6 {
		f.merge(fmt.Sprintf("aaa000%d", i+1), "change", 60-10*float64(i))
	}
	f.flux("prod", dns, "aaa0001", 59, configured)
	f.flux("prod", dns, "aaa0002", 49, "")
	f.flux("prod", dns, "aaa0003", 39, configured)
	f.flux("prod", dns, "aaa0004", 29, "")
	f.flux("prod", dns, "aaa0006", 9, configured)
	r := f.handoff(55)
	if len(r.Envs) != 1 || len(r.Envs[0].Changed) != 1 {
		t.Fatalf("%+v", r.Envs)
	}
	if got := numbers(r.Envs[0].Changed[0].PendingService); !slices.Equal(got, []string{"#0006", "#0005", "#0003"}) {
		t.Errorf("changes %q", got)
	}
}

// What is applied without a change for it is named, too, since somebody may have felt it.
func TestHandoffNamesWhatWasAppliedAgain(t *testing.T) {
	for _, sha := range []string{"aaa0001", "aaa0002"} {
		f := newFleet(t)
		f.merge("aaa0001", "first", 50)
		f.merge("aaa0002", "only staging", 40, "infra/staging/dns.yaml")
		f.flux("prod", dns, "aaa0001", 49, configured)
		f.flux("staging", dns, "aaa0002", 39, configured)
		f.flux("prod", dns, sha, 5, configured)
		env := f.handoff(8).Envs[0]
		if env.Env != "prod" || len(env.Changed) != 0 || len(env.SameVersion) != 1 || !slices.Equal(env.SameVersion[0].Services, []string{"dns"}) {
			t.Errorf("%s: in %s changed %+v, the same %+v", sha, env.Env, env.Changed, env.SameVersion)
		}
	}
}

// Retention deletes what changed nothing much sooner than the rest, but for what tells how
// things are or what a deploy brought.
func TestRetentionKeepsWhatTellsOfCommits(t *testing.T) {
	const day = 24
	f := newFleet(t)
	for i := range 6 {
		f.merge(fmt.Sprintf("aaa000%d", i+1), "change", (60-10*float64(i))*day)
	}
	f.flux("prod", dns, "aaa0001", 59*day, configured)
	f.flux("prod", dns, "aaa0002", 49*day, "")
	f.flux("prod", dns, "aaa0003", 45*day, "")
	f.flux("prod", dns, "aaa0004", 44*day, configured)
	f.flux("staging", dns, "aaa0004", 44*day, configured)
	f.flux("staging", dns, "aaa0005", 43*day, configured)
	f.flux("prod", dns, "aaa0005", 43*day, "")
	for sha, days := range map[string]float64{"aaa0002": 48, "aaa0003": 44.5, "aaa0004": 43.5, "aaa0005": 42} {
		f.flux("prod", db, sha, days*day, "")
	}
	want, brought := f.states(), f.brought("prod", dns, "aaa0004")
	needed, err := Needed(t.Context(), f.st, pnow.Add(-100*day*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.Retain(t.Context(), pnow, 100*day*time.Hour, 0, model.DefaultPreviews, needed); err != nil {
		t.Fatal(err)
	}
	if got := f.brought("prod", dns, "aaa0004"); !slices.Equal(got, brought) || !slices.Equal(got, []string{"#0004"}) {
		t.Errorf("brought %q, and %q before", got, brought)
	}
	f.expectStates("later", want)
	left, _, err := f.st.ListEvents(t.Context(), store.Filter{Kinds: []string{"reconcile"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range left {
		got = append(got, e.Title)
	}
	// The first about each commit, and the last of the other object.
	if want := []string{db + " prod aaa0005", dns + " prod aaa0005", dns + " prod aaa0003", dns + " prod aaa0002"}; !slices.Equal(got, want) {
		t.Errorf("left are %q, want %q", got, want)
	}
}

// What is set in the manifests of something that others make is a change, and so is a commit
// that was pushed without a pull request.
func TestAnImageOfOthersIsAChange(t *testing.T) {
	f := newFleet(t)
	f.merge("aaa0001", "first", 50)
	f.merge("aaa0002", "second", 40)
	f.event("acme/fleet", model.KindPush, "aaa0003", 30, []string{"infra/prod/dns.yaml"}, func(e *model.Event) {
		e.Title, e.Payload = "pin coredns", `{"image_bumps":[{"file":"infra/prod/dns.yaml","old":"1.11.0","new":"1.12.1"}]}`
	})
	f.flux("prod", dns, "aaa0001", 49, configured)
	f.flux("prod", dns, "aaa0003", 29, configured)
	if got := f.brought("prod", dns, "aaa0003"); !slices.Equal(got, []string{"aaa0003", "#0002"}) {
		t.Errorf("brought %q", got)
	}
}

// A change whose files are all for other environments waits for nothing.
func TestTheBoardKnowsWhomAChangeIsFor(t *testing.T) {
	f := newFleet(t)
	f.merge("aaa0001", "first", 50)
	f.merge("aaa0002", "only staging", 40, "infra/staging/dns.yaml")
	f.merge("aaa0003", "for both", 30, "infra/staging/dns.yaml", "infra/prod/dns.yaml")
	f.merge("aaa0004", "the base", 20, "infra/staging/dns.yaml", "infra/base/dns.yaml")
	for _, env := range []string{"staging", "prod"} {
		f.flux(env, dns, "aaa0001", 49, configured)
	}
	for sha, hours := range map[string]float64{"aaa0002": 39, "aaa0003": 29, "aaa0004": 19} {
		f.flux("staging", dns, sha, hours, configured)
	}
	got := f.changes()
	for sha, want := range map[string][]string{"aaa0002": {"staging"}, "aaa0003": {"prod", "staging"}, "aaa0004": nil} {
		if c := got[sha]; len(c.Stages) != 1 || !slices.Equal(c.OnlyFor, want) {
			t.Errorf("%q has %d stages and is only for %q, want %q", c.Title, len(c.Stages), c.OnlyFor, want)
		}
	}

	// Nothing is ever deployed to an environment of that name, so the rules and the clusters
	// may only call it something else.
	f.rules(normalize.Rule{Match: normalize.RuleMatch{Paths: []string{"infra/staging/**"}}, Set: normalize.RuleSet{Env: "stg"}})
	if c := f.changes()["aaa0002"]; len(c.OnlyFor) != 0 {
		t.Errorf("only for %q", c.OnlyFor)
	}
	f.expectStates("an unknown environment", map[string]string{"dns": "#0004 #0003 #0002"})
}

func TestWhereSaysWhomACommitIsFor(t *testing.T) {
	f := newFleet(t)
	f.merge("aaa0001", "only staging", 40, "infra/staging/main.tf")
	f.merge("aaa0002", "the base", 30, "infra/staging/main.tf", "infra/base/main.tf")
	for sha, want := range map[string][]string{
		"aaa0001": {"no build events for this sha (unknown, not fatal)", "all of its files are for staging", "no deploy of it is known"},
		"aaa0002": {"no build events for this sha (unknown, not fatal)", "no deploy of it is known"},
	} {
		r, err := Where(t.Context(), f.st, f.resolver(), sha40(sha), model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.Notes, want) {
			t.Errorf("%s: %q, want %q", sha, r.Notes, want)
		}
	}
}
