package query

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func (h history) overdue(muts ...func(*OverdueInput)) []OverdueItem {
	h.t.Helper()
	in := OverdueInput{Now: pnow, Previews: model.Previews{"pr-*"}}
	for _, m := range muts {
		m(&in)
	}
	r, err := Overdue(context.Background(), h.st, h.resolver(), in)
	if err != nil {
		h.t.Fatal(err)
	}
	return r.Items
}

// expect compares the items by check and subject.
func expect(t *testing.T, items []OverdueItem, want ...string) {
	t.Helper()
	got := []string{}
	for _, i := range items {
		got = append(got, i.Check+" "+i.Subject)
	}
	if !slices.Equal(got, append([]string{}, want...)) {
		t.Fatalf("got %q, want %q\n%+v", got, want, items)
	}
}

// promote merges the pull request that brings sha to env.
func (h history) promote(svc, env, rev, sha string, hours float64) {
	h.t.Helper()
	h.pr("70", "bump "+svc+" in "+env+" to "+sha, "bob", rev, hours, func(e *model.Event) {
		e.Service, e.Env = svc, env
		e.Payload = strings.ReplaceAll(bump, "aaa1111", sha)
	})
}

func sha7(prefix string, n int) string { return fmt.Sprintf("%s%04d", prefix, n) }

func TestOverdueMergedNeverDeployed(t *testing.T) {
	// Six promotions that took 12 min each, then one nobody saw arrive.
	setup := func(t *testing.T, age float64) history {
		h := newHistory(t)
		for i := range 6 {
			at := 200 - float64(i)*20
			h.promote("api", "prod", sha7("ab"+string(rune('a'+i)), i), sha7("ccc", i), at)
			h.deploy("api", "prod", sha7("ccc", i), at-0.2)
		}
		h.promote("api", "prod", "fff1111", "ddd1111", age)
		return h
	}

	t.Run("late", func(t *testing.T) {
		items := setup(t, 2).overdue()
		expect(t, items, "not_deployed api")
		i := items[0]
		if i.What != "sha-ddd1111 to prod" || i.Detail != "PR #70 by bob, merged 2 h ago; usually there within 12 min" {
			t.Errorf("%q: %q", i.What, i.Detail)
		}
		if i.Env != "prod" || i.Ref != "ddd1111" || !i.Since.Equal(pnow.Add(-2*time.Hour)) || !i.Due.Equal(i.Since.Add(24*time.Minute)) {
			t.Errorf("%+v", i)
		}
	})
	t.Run("still in time", func(t *testing.T) { expect(t, setup(t, 0.3).overdue()) })
	t.Run("arrived", func(t *testing.T) {
		h := setup(t, 2)
		h.deploy("api", "prod", "ddd1111", 1.9)
		expect(t, h.overdue())
	})
	t.Run("arrived by revision", func(t *testing.T) {
		h := setup(t, 2)
		h.deploy("api", "prod", "x", 1.9, func(e *model.Event) { e.Artifact, e.Ref = "", sha40("fff1111") })
		expect(t, h.overdue())
	})
	t.Run("failed, which did happen", func(t *testing.T) {
		h := setup(t, 2)
		h.deploy("api", "prod", "ddd1111", 1.9, func(e *model.Event) { e.Status = model.StatusFailed })
		expect(t, h.overdue())
	})
	t.Run("a newer one went out instead", func(t *testing.T) {
		h := setup(t, 2)
		h.deploy("api", "prod", "eee1111", 1)
		expect(t, h.overdue())
	})
	t.Run("only the old version reports again", func(t *testing.T) {
		h := setup(t, 2)
		h.deploy("api", "prod", sha7("ccc", 5), 1)
		expect(t, h.overdue(), "not_deployed api")
	})
	t.Run("a migration with nothing to do is no answer", func(t *testing.T) {
		h := setup(t, 2)
		h.put("goose up: nothing to do", 1.9, model.KindReconcile, func(e *model.Event) { e.Service, e.Env = "api", "prod" })
		expect(t, h.overdue(), "not_deployed api")
	})
	t.Run("was there before the merge", func(t *testing.T) {
		h := setup(t, 2)
		h.deploy("api", "prod", "ddd1111", 3)
		expect(t, h.overdue())
	})
	t.Run("nothing ever reports deploys there", func(t *testing.T) {
		h := newHistory(t)
		h.promote("api", "prod", "fff1111", "ddd1111", 20)
		h.deploy("api", "dev", "ddd1111", 21)
		expect(t, h.overdue())
	})
	t.Run("too little history", func(t *testing.T) {
		h := newHistory(t)
		h.deploy("api", "prod", "aaa1111", 30)
		h.promote("api", "prod", "fff1111", "ddd1111", 0.9)
		expect(t, h.overdue())
		h.promote("api", "prod", "fff2222", "ddd2222", 0.5) // the newest one counts
		h.promote("web", "prod", "fff3333", "ddd3333", 1.1)
		h.deploy("web", "prod", "aaa1111", 30)
		items := h.overdue()
		expect(t, items, "not_deployed web")
		if strings.Contains(items[0].Detail, "usually") {
			t.Errorf("claims to know what's usual: %q", items[0].Detail)
		}
	})
	t.Run("a preview", func(t *testing.T) {
		h := newHistory(t)
		h.deploy("api", "pr-12", "aaa1111", 30)
		h.promote("api", "pr-12", "fff1111", "ddd1111", 20)
		expect(t, h.overdue())
	})
}

func TestOverdueNeverFinished(t *testing.T) {
	started := func(e *model.Event) { e.Status = model.StatusStarted }
	took := func(d time.Duration) func(*model.Event) {
		return func(e *model.Event) { ms := d.Milliseconds(); e.DurationMS = &ms }
	}
	build := func(h history, name, sha string, hours float64, muts ...func(*model.Event)) {
		h.put(name, hours, model.KindBuild, func(e *model.Event) {
			e.Ref = sha40(sha)
			for _, m := range muts {
				m(e)
			}
		})
	}

	h := newHistory(t)
	for i := range 5 {
		h.deploy("api", "staging", sha7("ccc", i), 90-float64(i), took(20*time.Minute))
	}
	h.deploy("api", "staging", "ddd1111", 0.6, started) // twice the usual is 40 min
	expect(t, h.overdue())

	h = newHistory(t)
	for i := range 5 {
		h.deploy("api", "staging", sha7("ccc", i), 90-float64(i), took(20*time.Minute))
	}
	h.deploy("api", "staging", "ddd1111", 3, started)
	h.deploy("web", "staging", "ddd1111", 0.9, started) // no history: an hour
	h.deploy("old", "staging", "ddd1111", 3, started)
	h.deploy("old", "staging", "ddd2222", 2) // a newer one finished
	h.deploy("api", "pr-9", "ddd1111", 9, started)
	build(h, "Lint #4 started (main)", "ddd1111", 5, started)
	build(h, "Tests #4 started (main)", "ddd1111", 5, started)
	build(h, "Tests #5 success (main)", "ddd2222", 4)
	h.put("terraform apply", 6, model.KindInfraChange, started)
	h.put("goose up", 7, model.KindSchemaChange, started)
	h.put("dbmate up", 6, model.KindSchemaChange, func(e *model.Event) { e.Status, e.Service = model.StatusStarted, "films" }) // killed
	h.put("dbmate up, 9 times", 8, model.KindSchemaChange, func(e *model.Event) {
		e.Status, e.Service, e.Payload = model.StatusFailed, "films", `{"attempts":9,"last_attempt":"2026-07-20T11:00:00Z"}`
	})
	items := h.overdue()
	expect(t, items, "not_finished acme/api", "not_finished acme/api", "not_finished acme/api", "not_finished api")
	if items[0].What != "goose up" {
		t.Errorf("%+v", items[0])
	}
	items = items[1:]
	if i := items[2]; i.What != "deploy to staging" || i.Detail != "started 3 h ago; usually takes up to 20 min" {
		t.Errorf("%q: %q", i.What, i.Detail)
	}
	if items[0].What != "terraform apply" || items[1].What != "Lint build" || items[1].Detail != "started 5 h ago" {
		t.Errorf("%+v", items[:2])
	}
}

func TestOverdueWaiting(t *testing.T) {
	day := 24.0
	// Six versions that each reached prod 12 h after staging.
	setup := func(t *testing.T, age float64) history {
		h := newHistory(t)
		for i := range 6 {
			h.deploy("web", "staging", sha7("ccc", i), 28*day-float64(i)*2*day)
			h.deploy("web", "prod", sha7("ccc", i), 27.5*day-float64(i)*2*day)
		}
		h.deploy("web", "staging", "ddd1111", age)
		return h
	}

	t.Run("late", func(t *testing.T) {
		h := setup(t, 6*day)
		h.deploy("web", "staging", "ddd1111", 2) // reported again: still waiting since day 6
		items := h.overdue()
		expect(t, items, "waiting web")
		i := items[0]
		if i.What != "sha-ddd1111 in staging, not in prod" || i.Detail != "for 6 days; usually in prod within 12 h" || i.Env != "prod" || i.From != "staging" {
			t.Errorf("%+v", i)
		}
	})
	t.Run("never sooner than a day", func(t *testing.T) { expect(t, setup(t, 23).overdue()) })
	t.Run("went out", func(t *testing.T) {
		h := setup(t, 6*day)
		h.deploy("web", "prod", "ddd1111", 5*day)
		h.deploy("web", "prod", sha7("ccc", 5), 4*day) // and back again
		expect(t, h.overdue())
	})
	t.Run("a failed try", func(t *testing.T) {
		h := setup(t, 6*day)
		h.deploy("web", "prod", "ddd1111", 5*day, func(e *model.Event) { e.Status = model.StatusFailed })
		expect(t, h.overdue())
	})
	t.Run("prod runs something newer", func(t *testing.T) {
		h := setup(t, 6*day)
		h.pr("1", "staged", "bob", "ddd1111", 7*day)
		h.pr("2", "hotfix", "bob", "eee1111", 5*day)
		h.deploy("web", "prod", "eee1111", 4.9*day)
		expect(t, h.overdue())
	})
	t.Run("prod runs something newer without it", func(t *testing.T) {
		h := setup(t, 6*day)
		h.push("staged", "ddd1111", 7*day, after("ccc0005"))
		h.push("hotfix", "eee1111", 5*day, after("ccc0005"), otherBranch)
		h.push("before both", "ccc0005", 8*day, after("ccc0004"))
		h.deploy("web", "prod", "eee1111", 4.9*day)
		expect(t, h.overdue(), "waiting web")
	})
	t.Run("versions", func(t *testing.T) {
		h := newHistory(t)
		h.push("first", "ccc0000", 29*day, after("bbb0000"))
		// Staging gets two versions between those that go on to prod, 36 and 12 h later.
		for i := range 6 {
			at := 28*day - float64(i)*3*day
			a, b := sha7("ccc", 2*i+1), sha7("ccc", 2*i+2)
			h.push("change "+a, a, at+2, after(sha7("ccc", 2*i)))
			h.push("change "+b, b, at-day+2, after(a))
			h.tag(fmt.Sprintf("v0.%d.0", 2*i+1), a)
			h.tag(fmt.Sprintf("v0.%d.0", 2*i+2), b)
			h.deploy("api", "staging", "", at, version(fmt.Sprintf("0.%d.0", 2*i+1)))
			h.deploy("api", "staging", "", at-day, version(fmt.Sprintf("0.%d.0", 2*i+2)))
			h.deploy("api", "prod", "", at-1.5*day, version(fmt.Sprintf("0.%d.0", 2*i+2)))
		}
		expect(t, h.overdue())
		h.push("next", "ddd1111", 6*day, after("ccc0012"))
		h.tag("v0.13.0", "ddd1111")
		h.deploy("api", "staging", "", 5.9*day, version("0.13.0"))
		items := h.overdue()
		expect(t, items, "waiting api")
		if !strings.HasSuffix(items[0].Detail, "usually in prod within 36 h") {
			t.Errorf("both versions count: %q", items[0].Detail)
		}
		// Prod skips it.
		h.push("the one after", "ddd1112", 4*day, after("ddd1111"))
		h.tag("v0.14.0", "ddd1112")
		h.deploy("api", "prod", "", 3.9*day, version("0.14.0"), failed)
		expect(t, h.overdue())
	})
	t.Run("its promotion is merged", func(t *testing.T) {
		h := setup(t, 6*day)
		h.promote("web", "prod", "fff1111", "ddd1111", 5)
		expect(t, h.overdue(), "not_deployed web")
	})
	t.Run("versions that can't be compared", func(t *testing.T) {
		h := newHistory(t)
		rev := func(r string) func(*model.Event) {
			return func(e *model.Event) { e.Artifact, e.Ref = "", sha40(r) }
		}
		h.deploy("web", "prod", "x", 20*day, rev("1112222"))
		h.deploy("web", "staging", "y", 19*day, rev("3334444"))
		expect(t, h.overdue())
	})
	t.Run("a week without history, in the configured order", func(t *testing.T) {
		h := newHistory(t)
		h.deploy("web", "live", "aaa1111", 20*day)
		h.deploy("web", "lab", "bbb2222", 6*day)
		h.deploy("api", "live", "aaa1111", 20*day)
		h.deploy("api", "lab", "bbb2222", 8*day)
		h.deploy("new", "lab", "bbb2222", 9*day) // never was in live: maybe never meant to
		expect(t, h.overdue())
		expect(t, h.overdue(func(in *OverdueInput) { in.EnvOrder = []string{"Lab", "live"} }), "waiting api")
	})
}

func TestOverdueQuietSources(t *testing.T) {
	heard := func(h history, src model.Source, cluster string, every, from, to float64) {
		for at := from; at >= to; at -= every {
			h.put(fmt.Sprintf("%s %s %v", src, cluster, at), at, model.KindDeploy, func(e *model.Event) {
				e.Source, e.Cluster, e.Env, e.Repo = src, cluster, cluster, ""
			})
		}
	}
	h := newHistory(t)
	heard(h, model.SourceFlux, "staging", 6, 400, 48)
	heard(h, model.SourceFlux, "prod", 6, 401, 5)
	heard(h, model.SourceArgoCD, "dev", 0.1, 60, 40)       // busy for a day only
	heard(h, model.SourceHelm, "dev", 24, 400, 48)         // too few events to judge
	heard(h, model.SourceAlertmanager, "prod", 6, 400, 48) // no alerts is good
	heard(h, model.SourceGitHub, "", 6, 400, 48)           // the poller answers for it
	poller := func(in *OverdueInput) { in.Polled = []PollHealth{{Source: "github"}} }

	items := h.overdue(poller)
	expect(t, items, "quiet flux")
	i := items[0]
	if i.What != "staging" || !strings.HasSuffix(i.Detail, "; never over 6 h in the last 30 days") || i.Env != "staging" {
		t.Errorf("%+v", i)
	}
	last := i.Since

	// A repeat that wasn't stored is a sign of life.
	expect(t, h.overdue(poller, func(in *OverdueInput) {
		in.Heard = map[Stream]time.Time{{Source: "flux", Cluster: "staging"}: pnow.Add(-time.Hour)}
	}))
	expect(t, h.overdue(), "quiet flux", "quiet github")

	// Trouble in the same place may only be a sign of the silence.
	h.deploy("api", "staging", "aaa1111", pnow.Sub(last).Hours()+1, func(e *model.Event) { e.Cluster = "staging" })
	h.promote("api", "staging", "fff1111", "ddd1111", 20)
	items = h.overdue(poller)
	expect(t, items, "not_deployed api", "quiet flux")
	if !strings.Contains(items[0].Note, "flux (staging)") {
		t.Errorf("note %q", items[0].Note)
	}
}

func TestOverduePollers(t *testing.T) {
	h := newHistory(t)
	at := func(min int) time.Time { return pnow.Add(-time.Duration(min) * time.Minute) }
	items := h.overdue(func(in *OverdueInput) {
		in.Polled = []PollHealth{
			{Source: "github", Every: time.Minute, FailingSince: at(40), Repos: []string{"acme/api", "acme/web", "acme/x"}},
			{Source: "gitlab", Every: 20 * time.Minute, FailingSince: at(40), Repos: []string{"acme/y"}},
		}
	})
	expect(t, items, "quiet github")
	if i := items[0]; i.What != "poller" || i.Detail != "failing for 40 min, for acme/api and 2 more; wtc doctor says why" {
		t.Errorf("%+v", i)
	}
}

func TestOverdueScopeAndIgnore(t *testing.T) {
	h := newHistory(t)
	for _, svc := range []string{"api", "web"} {
		h.deploy(svc, "prod", "aaa1111", 30, func(e *model.Event) { e.Owner = "team-" + svc })
		h.promote(svc, "prod", sha7("fff", len(svc)), "ddd1111", 20)
		h.deploy(svc, "staging", "ccc1111", 10, func(e *model.Event) { e.Status = model.StatusStarted })
	}
	failing := func(in *OverdueInput) {
		in.Polled = []PollHealth{{Source: "github", FailingSince: pnow.Add(-time.Hour)}}
	}
	only := func(s store.AggScope) func(*OverdueInput) { return func(in *OverdueInput) { in.Scope = s } }
	expect(t, h.overdue(failing, only(store.AggScope{Services: []string{"web"}})), "not_deployed web", "not_finished web")

	ignore := func(rules ...OverdueIgnore) func(*OverdueInput) {
		return func(in *OverdueInput) {
			c, err := CompileOverdueIgnore(rules)
			if err != nil {
				t.Fatal(err)
			}
			in.Ignore = c
		}
	}
	expect(t, h.overdue(failing, ignore(
		OverdueIgnore{Service: "w*"}, OverdueIgnore{Check: "not_finished", Env: "staging"}, OverdueIgnore{Source: "github"},
	)), "not_deployed api")

	for _, bad := range []OverdueIgnore{{}, {Check: "late"}} {
		if _, err := CompileOverdueIgnore([]OverdueIgnore{bad}); err == nil {
			t.Errorf("%+v is accepted", bad)
		}
	}
}

func TestOverdueKeysTellItemsApart(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 30)
	h.promote("api", "prod", "fff1111", "ddd1111", 20)
	first := h.overdue()[0].Key
	if again := h.overdue(func(in *OverdueInput) { in.Now = pnow.Add(time.Hour) }); again[0].Key != first {
		t.Errorf("the same item is called %q, then %q", first, again[0].Key)
	}
	h.promote("api", "prod", "fff2222", "ddd2222", 10)
	if next := h.overdue()[0].Key; next == first {
		t.Errorf("two promotions are both called %q", next)
	}
}
