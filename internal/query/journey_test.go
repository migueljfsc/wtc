package query

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// board says in which environments each change is, by its title: "prod", "prod failed" or
// "prod gone", and "prod unchanged" where it changes nothing.
func (h history) board(hours float64) map[string]string {
	h.t.Helper()
	r, err := Changesets(h.t.Context(), h.st, h.resolver(), pnow.Add(-time.Duration(hours*float64(time.Hour))), pnow, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		h.t.Fatal(err)
	}
	r.SortEnvs(nil)
	out := map[string]string{}
	for _, c := range r.Changesets {
		var in []string
		for _, s := range c.Stages {
			switch {
			case s.RolledBack != nil:
				in = append(in, s.Env+" gone")
			case s.Status == model.StatusSucceeded:
				in = append(in, s.Env)
			default:
				in = append(in, s.Env+" "+string(s.Status))
			}
		}
		for _, env := range c.Unchanged {
			in = append(in, env+" unchanged")
		}
		if _, twice := out[c.Title]; twice {
			h.t.Errorf("%q is there twice", c.Title)
		}
		out[c.Title] = strings.Join(in, ", ")
	}
	return out
}

func (h history) expect(what string, hours float64, want map[string]string) {
	h.t.Helper()
	got := h.board(hours)
	if maps.Equal(got, want) {
		return
	}
	var lines []string
	for title := range got {
		if _, ok := want[title]; !ok {
			lines = append(lines, fmt.Sprintf("  %q is there, in %q", title, got[title]))
		}
	}
	for title, envs := range want {
		if g, ok := got[title]; !ok {
			lines = append(lines, fmt.Sprintf("  %q is missing", title))
		} else if g != envs {
			lines = append(lines, fmt.Sprintf("  %q is in %q, want %q", title, g, envs))
		}
	}
	slices.Sort(lines)
	h.t.Errorf("%s:\n%s", what, strings.Join(lines, "\n"))
}

// replaced are the titles of the changes that something newer took the place of in prod.
func (h history) replaced() []string {
	h.t.Helper()
	r, err := Changesets(h.t.Context(), h.st, h.resolver(), pnow.Add(-100*24*time.Hour), pnow, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, c := range r.Changesets {
		if slices.ContainsFunc(c.Replaced, model.DefaultPreviews.Match) {
			h.t.Errorf("%s was replaced in %q", c.Title, c.Replaced)
		}
		if slices.Contains(c.Replaced, "prod") {
			out = append(out, c.Title)
		}
	}
	slices.Sort(out)
	return out
}

func TestReplaced(t *testing.T) {
	// Only builds are known, so nobody can say what else a version has in it.
	h := newHistory(t)
	build := func(sha string, hours float64, services ...string) {
		for _, s := range services {
			h.put("build of "+s+" "+sha, hours, model.KindBuild, func(e *model.Event) { e.Ref, e.Service = sha40(sha), s })
		}
	}
	build("aaa0001", 50, "api")
	build("bbb0001", 40, "api", "web")
	build("ccc0001", 30, "api")
	h.deploy("api", "staging", "aaa0001", 49)
	h.deploy("api", "staging", "bbb0001", 39)
	h.deploy("web", "staging", "bbb0001", 39)
	h.deploy("api", "staging", "ccc0001", 29)
	h.deploy("api", "pr-7", "ccc0001", 29)
	h.deploy("api", "prod", "ccc0001", 28)
	if got := h.replaced(); !slices.Equal(got, []string{"build of api aaa0001"}) {
		t.Errorf("only api is newer in prod: %q", got)
	}
	build("ddd0001", 20, "web")
	h.deploy("web", "prod", "ddd0001", 19)
	if got := h.replaced(); len(got) != 2 || !strings.HasSuffix(got[1], "bbb0001") {
		t.Errorf("both are newer in prod: %q", got)
	}
	// Prod went back to what it ran before all of them.
	build("0000001", 60, "api")
	h.deploy("api", "prod", "0000001", 10, func(e *model.Event) { e.Kind = model.KindRollback })
	if got := h.replaced(); len(got) != 0 {
		t.Errorf("an older one is in prod: %q", got)
	}

	// The one in prod is only known from a deploy, which was repeated since.
	h = newHistory(t)
	h.pr("1", "list orders", "ana", "bbb0001", 40)
	h.deploy("api", "staging", "bbb0001", 39)
	h.deploy("api", "prod", "aaa0001", 28)
	if got := h.replaced(); len(got) != 0 {
		t.Errorf("nobody has told of the one in prod: %q", got)
	}

	// Here the commits say that prod doesn't have it.
	h = newHistory(t)
	h.pr("1", "list orders", "ana", "aaa0001", 50, after("aaa0000"))
	h.pr("2", "for the old release", "zoe", "bbb0001", 40, onBranch("release/1.x"))
	h.pr("3", "cache prices", "bob", "ccc0001", 30, after("aaa0001"))
	h.deploy("api", "staging", "bbb0001", 39)
	h.deploy("api", "prod", "ccc0001", 28)
	if got := h.replaced(); len(got) != 0 {
		t.Errorf("known: %q", got)
	}
}

// after sets the parents of a pushed commit.
func after(shas ...string) func(*model.Event) {
	return func(e *model.Event) {
		f := normalize.Facts{Event: "push", PathsTruncated: true}
		for _, s := range shas {
			f.Parents = append(f.Parents, sha40(s))
		}
		e.Facts = normalize.EncodeFactsRecord(f, nil)
	}
}

func onBranch(name string) func(*model.Event) {
	return func(e *model.Event) {
		e.Facts = normalize.EncodeFactsRecord(normalize.Facts{Branch: name, OtherBranch: true, PathsTruncated: true}, nil)
	}
}

// version is an image tag that holds no commit.
func version(v string) func(*model.Event) {
	return func(e *model.Event) { e.Artifact = "ghcr.io/acme/" + e.Service + ":" + v }
}

// releases has two pull requests in 0.6.0, and one that came later. Dev gets each commit,
// the others get versions.
func releases(t *testing.T) history {
	h := newHistory(t)
	h.push("first", "aaa0001", 100, after("aaa0000"))
	h.push("bump: version 0.4.0 → 0.5.0", "aaa0002", 99, after("aaa0001"))
	h.tag("v0.5.0", "aaa0002")
	h.pr("1", "list orders", "ana", "bbb0001", 50)
	h.push("list orders (#1)", "bbb0001", 50, after("aaa0002"))
	h.pr("2", "faster checkout", "bob", "bbb0002", 40)
	h.push("faster checkout (#2)", "bbb0002", 40, after("bbb0001"))
	h.push("bump: version 0.5.0 → 0.6.0", "bbb0003", 39, after("bbb0002"))
	h.push("bump: prepare 0.7.0-SNAPSHOT [skip ci]", "bbb0004", 38.9, after("bbb0003"))
	h.tag("v0.6.0", "bbb0003")
	h.pr("3", "cache prices", "ana", "ccc0001", 20)
	h.push("cache prices (#3)", "ccc0001", 20, after("bbb0004"))

	h.deploy("api", "dev", "aaa0001", 98)
	h.deploy("api", "staging", "", 97, version("0.5.0"))
	h.deploy("api", "prod", "", 96, version("0.5.0"))
	h.deploy("api", "dev", "bbb0001", 49)
	h.deploy("api", "dev", "bbb0002", 39.5)
	h.deploy("api", "staging", "", 30, version("0.6.0"))
	h.deploy("api", "dev", "ccc0001", 19)
	return h
}

func TestAVersionHoldsWhatWasMergedBefore(t *testing.T) {
	h := releases(t)
	h.expect("in staging", 72, map[string]string{
		"list orders": "dev, staging", "faster checkout": "dev, staging", "cache prices": "dev",
	})
	h.deploy("api", "prod", "", 10, version("0.6.0"))
	h.expect("in prod", 72, map[string]string{
		"list orders": "dev, staging, prod", "faster checkout": "dev, staging, prod", "cache prices": "dev",
	})
	h.expect("merged before the period", 12, map[string]string{"list orders": "prod", "faster checkout": "prod"})

	r, err := DORA(t.Context(), h.st, h.resolver(), DORAInput{Since: pnow.Add(-12 * time.Hour), Until: pnow})
	if err != nil || len(r.LeadTime) != 1 || r.LeadTime[0].Env != "prod" || r.LeadTime[0].Samples != 2 || *r.LeadTime[0].MedianSeconds != (35*time.Hour).Seconds() {
		t.Errorf("lead time of two changes that took 40 and 30 hours: %+v, %v", r.LeadTime, err)
	}
}

// The version before can be older than the ledger. What a release brought doesn't depend on
// how long the period is then, either.
func TestAfterAVersionFromBeforeTheLedger(t *testing.T) {
	h := newHistory(t)
	h.tag("v0.5.0", "aaa0002")
	h.tag("v0.6.0", "bbb0002")
	h.pr("1", "list orders", "ana", "bbb0001", 50)
	h.pr("2", "faster checkout", "bob", "bbb0002", 40)
	h.deploy("api", "prod", "", 60, version("0.5.0"))
	h.deploy("api", "prod", "", 10, version("0.6.0"))
	for _, hours := range []float64{12, 45} {
		h.expect(fmt.Sprint(hours, " hours"), hours, map[string]string{"list orders": "prod", "faster checkout": "prod"})
	}
}

func TestAFailedVersionHoldsThem(t *testing.T) {
	h := releases(t)
	h.deploy("api", "prod", "", 10, version("0.6.0"), failed)
	h.expect("failed", 72, map[string]string{
		"list orders": "dev, staging, prod failed", "faster checkout": "dev, staging, prod failed", "cache prices": "dev",
	})
	h.tag("v0.7.0", "ccc0001")
	h.deploy("api", "prod", "", 9, version("0.7.0"))
	all := map[string]string{"list orders": "dev, staging, prod", "faster checkout": "dev, staging, prod", "cache prices": "dev, prod"}
	h.expect("the next worked", 72, all)

	// A Kustomization works before the HelmRelease in it does.
	h = releases(t)
	h.deploy("api", "prod", "", 10, version("0.6.0"))
	h.deploy("api", "prod", "", 9.9, version("0.6.0"), failed)
	h.expect("applied, but failed", 72, map[string]string{
		"list orders": "dev, staging, prod failed", "faster checkout": "dev, staging, prod failed", "cache prices": "dev",
	})
}

func TestARollbackTakesThemBack(t *testing.T) {
	h := releases(t)
	h.deploy("api", "prod", "", 10, version("0.6.0"))
	h.deploy("api", "prod", "", 5, version("0.5.0"), rollback)
	h.expect("rolled back", 72, map[string]string{
		"list orders": "dev, staging, prod gone", "faster checkout": "dev, staging, prod gone", "cache prices": "dev",
	})
	h.tag("v0.7.0", "ccc0001")
	h.deploy("api", "prod", "", 1, version("0.7.0"))
	h.expect("back with the next", 72, map[string]string{
		"list orders": "dev, staging, prod", "faster checkout": "dev, staging, prod", "cache prices": "dev, prod",
	})
}

// A branch that was merged later has older commits.
func TestAVersionHoldsNoBranchThatCameLater(t *testing.T) {
	h := newHistory(t)
	h.push("first", "aaa0001", 100, after("aaa0000"))
	h.push("start of the branch", "bbb0001", 60, after("aaa0001"))
	h.push("fix rounding", "aaa0002", 50, after("aaa0001"))
	h.push("Merge pull request #7 from acme/menu", "ccc0001", 30, after("aaa0002", "bbb0001"))
	h.pr("7", "new menu", "ana", "ccc0001", 30)
	h.deploy("api", "prod", "aaa0001", 90)
	h.deploy("api", "prod", "aaa0002", 40)
	h.expect("before the merge", 72, map[string]string{"fix rounding": "prod", "new menu": ""})
	h.deploy("api", "prod", "ccc0001", 20)
	h.expect("after it", 72, map[string]string{"fix rounding": "prod", "new menu": "prod"})
}

// Without the pushes, only the time of a merge says what came before.
func TestAVersionHoldsWhatIsOlder(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "list orders", "ana", "bbb0001", 50)
	h.pr("2", "faster checkout", "bob", "bbb0002", 40)
	h.pr("3", "cache prices", "ana", "ccc0001", 20)
	h.pr("9", "of another repo", "zoe", "fff0001", 45, func(e *model.Event) { e.Repo = "acme/web" })
	h.push("on a branch", "ddd0001", 45, onBranch("feat/menu"))
	h.pr("8", "for the old release", "zoe", "ddd0002", 44, onBranch("release/1.x"))
	h.deploy("api", "prod", "bbb0002", 10)
	h.expect("merges alone", 72, map[string]string{
		"list orders": "prod", "faster checkout": "prod", "cache prices": "", "of another repo": "", "on a branch": "", "for the old release": "",
	})
	// Nobody knows what else is in the build of a branch.
	h.put("CI #12 success (hotfix/tax)", 9, model.KindBuild, func(e *model.Event) { e.Ref = sha40("eee0001") })
	h.deploy("api", "staging", "eee0001", 8)
	h.expect("a build of a branch", 72, map[string]string{
		"list orders": "prod", "faster checkout": "prod", "cache prices": "", "of another repo": "", "on a branch": "", "for the old release": "",
		"CI #12 success (hotfix/tax)": "staging",
	})
}

// touching says which files a merge changed.
func touching(files ...string) func(*model.Event) {
	return func(e *model.Event) {
		e.Facts = normalize.EncodeFactsRecord(normalize.Facts{Event: "pull_request", Paths: files}, nil)
	}
}

// A repo can hold the code of a service and its manifests, which every commit is applied from.
func TestManifestsNextToTheCode(t *testing.T) {
	const prod = "infrastructure/flux/prod/api/"
	setup := func(t *testing.T) overlays {
		o := overlays{newHistory(t)}
		o.pr("1", "list orders", "ana", "aaa0001", 50, touching("src/orders.go"))
		o.tag("v0.5.0", "aaa0001")
		o.bump("bbb0001", "api", "prod", 45, prod+"helmrelease.yaml=0.4.0>0.5.0")
		o.apply("bbb0001", 44, "prod")
		return o
	}
	promoted := map[string]string{"list orders": "prod"}
	with := func(title, envs string) map[string]string {
		out := maps.Clone(promoted)
		out[title] = envs
		return out
	}

	o := setup(t)
	o.pr("2", "more memory", "bob", "ccc0001", 30, touching(prod+"values.yaml", "README.md"))
	o.apply("ccc0001", 29, "prod")
	o.reconcile("api", "dev", "ccc0001", 29)
	o.expect("only manifests", 72, with("more memory", "prod, dev unchanged"))

	o = setup(t)
	o.pr("2", "a new setting", "bob", "ccc0001", 30, touching("src/config.go", prod+"values.yaml"))
	o.apply("ccc0001", 29, "prod")
	o.reconcile("api", "dev", "ccc0001", 29)
	o.expect("the manifests are there, the code isn't", 72, with("a new setting", ""))

	o = overlays{newHistory(t)}
	o.pr("1", "list orders", "ana", "aaa0001", 50, touching("src/orders.go"))
	o.pr("2", "set up prod", "bob", "bbb0001", 45, touching(prod+"helmrelease.yaml", prod+"namespace.yaml", "README.md"), func(e *model.Event) {
		e.Service, e.Env, e.Payload = "api", "prod", `{"image_bumps":[{"file":"`+prod+`helmrelease.yaml","new":"sha-aaa0001"}]}`
	})
	o.pr("3", "promote", "bob", "bbb0002", 40, touching(prod+"helmrelease.yaml", prod+"Chart.yaml", "README.md"), func(e *model.Event) {
		e.Service, e.Env, e.Payload = "api", "prod", `{"image_bumps":[{"file":"`+prod+`helmrelease.yaml","new":"sha-aaa0001"}]}`
	})
	o.apply("bbb0001", 44, "prod")
	o.apply("bbb0002", 39, "prod")
	o.expect("a promotion that brings more than an image", 72, with("set up prod", "prod"))

	o = setup(t)
	o.bump("ccc0001", "api", "prod", 30, prod+"helmrelease.yaml=0.5.0>sha-aaa0001")
	o.deploy("api", "dev", "ccc0001", 29)
	o.expect("a promotion with code in it", 72, map[string]string{"list orders": "dev, prod", "bump ccc0001": "dev"})

	o = setup(t)
	o.pr("2", "more memory", "bob", "ccc0001", 30, touching(prod+"values.yaml"), func(e *model.Event) { e.Service, e.Env = "api", "prod" })
	o.pr("3", "cache prices", "ana", "ddd0001", 29.99, touching("src/prices.go"))
	o.apply("ddd0001", 29, "prod")
	want := with("more memory", "prod")
	want["cache prices"] = ""
	o.expect("applied with the next commit", 72, want)
}

// arrivals says how many hours ago each change came to prod, by its title. "?" is a change
// that is there, but may have been before anyone told of it.
func (h history) arrivals() map[string]string {
	h.t.Helper()
	r, err := Changesets(h.t.Context(), h.st, h.resolver(), pnow.Add(-72*time.Hour), pnow, store.AggScope{}, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[string]string{}
	for _, c := range r.Changesets {
		for _, s := range c.Stages {
			switch {
			case s.Env != "prod" || s.Status != model.StatusSucceeded:
			case s.RolledBack != nil:
				out[c.Title] = "gone"
			case s.Arrived == nil:
				out[c.Title] = "?"
			default:
				out[c.Title] = fmt.Sprint(int(pnow.Sub(*s.Arrived).Hours()))
			}
		}
	}
	return out
}

func TestWhenAChangeArrived(t *testing.T) {
	const prod = "infrastructure/flux/prod/api/"
	o := overlays{newHistory(t)}
	o.pr("1", "list orders", "ana", "aaa0001", 60, touching("src/orders.go"))
	o.pr("2", "faster checkout", "bob", "aaa0002", 50, touching("src/checkout.go"))
	o.pr("5", "two replicas", "ana", "aaa0003", 47, touching(prod+"values.yaml"), func(e *model.Event) { e.Service, e.Env = "api", "prod" })
	o.bump("bbb0001", "api", "prod", 45, prod+"helmrelease.yaml=sha-0000000>sha-aaa0002")
	o.apply("bbb0001", 44, "prod")
	// Nobody knows what was there before the first deploy.
	want := map[string]string{"list orders": "?", "faster checkout": "44", "two replicas": "?"}
	if got := o.arrivals(); !maps.Equal(got, want) {
		t.Errorf("the first deploy: %v, want %v", got, want)
	}

	// Manifests stay, whatever image runs next to them.
	o.pr("3", "more memory", "ana", "ccc0001", 40, touching(prod+"values.yaml"))
	o.apply("ccc0001", 39, "prod")
	o.pr("4", "cache prices", "ana", "ddd0001", 30, touching("src/prices.go"))
	o.bump("ddd0002", "api", "prod", 25, prod+"helmrelease.yaml=sha-aaa0002>sha-ddd0001")
	o.apply("ddd0002", 24, "prod")
	o.bump("ddd0003", "api", "prod", 15, prod+"helmrelease.yaml=sha-ddd0001>sha-aaa0002")
	o.apply("ddd0003", 14, "prod")
	want["more memory"], want["cache prices"] = "39", "gone"
	if got := o.arrivals(); !maps.Equal(got, want) {
		t.Errorf("after going back to an older image: %v, want %v", got, want)
	}
}

// An image says nothing about the manifests that were in its repo when it was built.
func TestAnImageBringsNoManifests(t *testing.T) {
	const flux = "infrastructure/flux/"
	o := overlays{newHistory(t)}
	o.pr("1", "list orders", "ana", "aaa0001", 60, touching("src/orders.go"))
	o.bump("aaa0002", "api", "staging", 59, flux+"staging/api.yaml=sha-0000000>sha-aaa0001")
	o.apply("aaa0002", 58, "staging")
	o.pr("2", "more memory in prod", "bob", "bbb0001", 50, touching(flux+"prod/api.yaml"), func(e *model.Event) { e.Env, e.Service = "prod", "api" })
	o.pr("3", "cache prices", "ana", "ccc0001", 40, touching("src/prices.go"))
	o.bump("ccc0002", "api", "staging", 39, flux+"staging/api.yaml=sha-aaa0001>sha-ccc0001")
	o.apply("ccc0002", 38, "staging")
	o.expect("in staging", 72, map[string]string{"list orders": "staging", "more memory in prod": "", "cache prices": "staging"})
}

// What a pull request changed can be any of the services in its repo.
func TestARepoWithSeveralServices(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "who knows what", "ana", "aaa0001", 50)
	h.pr("2", "menu", "bob", "aaa0002", 45, service("web"))
	h.pr("3", "prices", "ana", "aaa0003", 40, service("api"))
	h.deploy("api", "staging", "aaa0003", 30)
	h.deploy("web", "staging", "aaa0003", 30)
	h.deploy("api", "prod", "aaa0000", 60)
	h.deploy("web", "prod", "aaa0000", 60)
	h.deploy("api", "prod", "aaa0003", 20)
	h.expect("one of them", 55, map[string]string{"who knows what": "staging", "menu": "staging", "prices": "staging, prod"})
	h.deploy("web", "prod", "aaa0003", 10)
	h.expect("both", 55, map[string]string{"who knows what": "staging, prod", "menu": "staging, prod", "prices": "staging, prod"})

	// One that isn't in an environment at all can't be missed there.
	h = newHistory(t)
	h.pr("1", "who knows what", "ana", "aaa0001", 50)
	h.pr("2", "menu", "bob", "aaa0002", 45, service("web"))
	h.pr("3", "prices", "ana", "aaa0003", 40, service("api"))
	h.deploy("api", "staging", "aaa0003", 30)
	h.deploy("web", "staging", "aaa0003", 30)
	h.deploy("api", "prod", "aaa0003", 20)
	h.expect("only one is in prod", 55, map[string]string{"who knows what": "staging, prod", "menu": "staging", "prices": "staging, prod"})
}

func TestWhatIsNoChange(t *testing.T) {
	o := overlays{newHistory(t)}
	o.pr("1", "list orders", "ana", "aaa0001", 50)
	o.deploy("api", "dev", "aaa0001", 49)
	o.bump("bbb0001", "api", "prod", 45, prodFile+"=sha-0000000>sha-aaa0001")
	ci := func(title, sha string, hours float64, muts ...func(*model.Event)) {
		o.put(title, hours, model.KindBuild, func(e *model.Event) {
			e.Ref = sha40(sha)
			for _, m := range muts {
				m(e)
			}
		})
	}
	ci("Checks #7 success (main)", "bbb0001", 44)
	o.push("docs: typo [skip ci]", "ccc0001", 43)
	o.push("chore(release): 1.2.0", "ddd0001", 42)
	o.tag("v1.2.0", "ddd0001")
	o.expect("a promotion, a commit nobody builds and a release", 72, map[string]string{"list orders": "dev"})

	ci("Release #1 failed (main)", "ddd0001", 41, failed)
	o.expect("a release that can't be built", 72, map[string]string{"list orders": "dev", "chore(release): 1.2.0": ""})

	h := newHistory(t)
	h.push("release 1.2.0", "ddd0001", 42)
	h.tag("v1.2.0", "ddd0001")
	h.deploy("api", "prod", "", 40, version("1.2.0"))
	h.expect("nothing else is known", 72, map[string]string{"release 1.2.0": "prod"})
}

// Nobody has told of what production ran before wtc was there.
func TestChangeKnownFromItsDeploys(t *testing.T) {
	h := newHistory(t)
	h.tag("v1.4.0", "aaa0001")
	h.deploy("api", "prod", "", 20, version("1.4.0"), func(e *model.Event) { e.Title = "HelmRelease prod/api: UpgradeSucceeded" })
	h.expect("a release", 30, map[string]string{"1.4.0": "prod"})
}

func TestWhereIsAVersion(t *testing.T) {
	h := releases(t)
	h.deploy("api", "prod", "", 10, version("0.6.0"))
	envs := func(ref string) (string, []string) {
		t.Helper()
		r, err := Where(t.Context(), h.st, h.resolver(), ref, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.SortEnvs(nil)
		var out []string
		for _, we := range r.Envs {
			out = append(out, fmt.Sprintf("%s %s", we.Env, pnow.Sub(we.Applied.TS)))
		}
		return strings.Join(out, ", "), r.Notes
	}
	for ref, want := range map[string]string{
		"bbb0001": "dev 49h0m0s, staging 30h0m0s, prod 10h0m0s",
		"ccc0001": "dev 19h0m0s",
		"0.6.0":   "dev 19h0m0s, staging 30h0m0s, prod 10h0m0s",
		"v0.6.0":  "dev 19h0m0s, staging 30h0m0s, prod 10h0m0s",
	} {
		if got, notes := envs(ref); got != want {
			t.Errorf("%s is in %q, want %q; %q", ref, got, want, notes)
		}
	}
	if _, notes := envs("ccc0001"); !slices.Contains(notes, "not in prod, staging yet, where 0.6.0 runs") {
		t.Errorf("notes: %q", notes)
	}

	if _, err := h.st.SaveGitTags(t.Context(), []model.GitTag{{Source: model.SourceGitHub, Repo: "acme/web", Name: "v0.6.0", Commit: sha40("fff0001")}}); err != nil {
		t.Fatal(err)
	}
	if got, notes := envs("0.6.0"); got != "" || len(notes) != 1 || notes[0] != `"0.6.0" can be bbb0003 of acme/api, fff0001 of acme/web. Name the image as well, as in api:0.6.0` {
		t.Errorf("a version of two repos: %q, %q", got, notes)
	}
	if got, _ := envs("api:0.6.0"); got != "dev 19h0m0s, staging 30h0m0s, prod 10h0m0s" {
		t.Errorf("the one of api: %q", got)
	}
}

// Production can run what was released before wtc was there.
func TestWhereOfAnOldRelease(t *testing.T) {
	h := newHistory(t)
	h.tag("v1.4.0", "aaa0001")
	h.tag("v11.4.0", "bbb0001")
	h.pr("9", "Release api 1.4.0 to prod", "ana", "ccc0001", 21, func(e *model.Event) {
		e.Env, e.Service, e.Payload = "prod", "api", `{"image_bumps":[{"file":"infrastructure/prod/api.yaml","old":"v1.3.0","new":"v1.4.0"}]}`
	})
	h.deploy("api", "prod", "", 20, version("v1.4.0"))
	h.deploy("api", "staging", "", 10, version("v11.4.0"))
	for _, asked := range []string{"1.4.0", "aaa0001"} {
		r, err := Where(t.Context(), h.st, h.resolver(), asked, model.Previews{})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Envs) != 1 || r.Envs[0].Env != "prod" || r.Envs[0].Intent == nil || r.Envs[0].Intent.Actor != "ana" {
			t.Errorf("%s: %+v, %q", asked, r.Envs, r.Notes)
		}
	}
}

// A repo that holds the manifests of all environments reaches them with every commit.
func TestWhereSaysOnceWhatRunsInstead(t *testing.T) {
	o := overlays{newHistory(t)}
	const flux = "infrastructure/flux/"
	o.pr("1", "list orders", "ana", "aaa0001", 50, touching("src/orders.go"), after("aaa0000"))
	o.bump("aaa0002", "api", "staging", 49, flux+"staging/api.yaml=sha-0000000>sha-aaa0001")
	o.apply("aaa0002", 48, "staging", "prod")
	o.pr("2", "cache prices", "bob", "bbb0001", 40, touching("src/prices.go"), after("aaa0002"))
	o.apply("bbb0001", 39, "staging", "prod")
	r, err := Where(t.Context(), o.st, o.resolver(), "bbb0001", model.Previews{})
	if err != nil {
		t.Fatal(err)
	}
	of := func(env string) (out []string) {
		for _, n := range r.Notes {
			if strings.Contains(n, env) {
				out = append(out, n)
			}
		}
		return out
	}
	if got := of("staging"); len(got) != 1 {
		t.Errorf("staging: %q", got)
	}
}
