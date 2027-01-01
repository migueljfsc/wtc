package query

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// waiting lists the changes of the last days together with those that wait, newest first, and
// the services that the target lacks.
func (h history) waiting(hours float64, scope store.AggScope) (changes, absent []string) {
	h.t.Helper()
	tags := h.resolver()
	r, err := Changesets(h.t.Context(), h.st, tags, pnow.Add(-time.Duration(hours*float64(time.Hour))), pnow, scope, model.DefaultPreviews)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := r.AddWaiting(h.t.Context(), h.st, tags, scope, model.DefaultPreviews, nil); err != nil {
		h.t.Fatal(err)
	}
	for _, c := range r.Changesets {
		changes = append(changes, short(c.Sha))
	}
	return changes, r.Absent
}

// What waits does so however long ago it was merged.
func TestWaitingIsOlderThanThePeriod(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 800)
	h.deploy("api", "staging", "aaa1111", 790)
	h.deploy("api", "prod", "aaa1111", 780)
	h.pr("2", "Sort orders", "bob", "bbb2222", 700)
	h.pr("3", "Cache prices", "carol", "ccc3333", 690)
	h.deploy("api", "staging", "ccc3333", 680)
	h.pr("4", "Batch the exports", "dave", "ddd4444", 300)
	h.deploy("api", "dev", "ddd4444", 290)
	h.deploy("api", "pr-7", "ddd4444", 289)
	h.pr("5", "Show totals", "erin", "eee5555", 2)

	web := func(e *model.Event) { e.Repo, e.Service = "acme/web", "web" }
	h.pr("6", "First version", "erin", "fff6666", 500, web)
	h.deploy("web", "staging", "fff6666", 490, web)

	changes, absent := h.waiting(24, store.AggScope{})
	if want := []string{"eee5555", "ddd4444", "ccc3333", "bbb2222"}; !slices.Equal(changes, want) {
		t.Errorf("changes = %v, want %v", changes, want)
	}
	if !slices.Equal(absent, []string{"web"}) {
		t.Errorf("absent = %v", absent)
	}
	if changes, _ := h.waiting(1000, store.AggScope{}); len(changes) != 6 {
		t.Errorf("with everything in the period: %v", changes)
	}
	if changes, absent := h.waiting(24, store.AggScope{Services: []string{"web"}}); len(changes) > 0 || !slices.Equal(absent, []string{"web"}) {
		t.Errorf("of web: %v, %v", changes, absent)
	}

	h.deploy("api", "prod", "ddd4444", 1)
	if changes, _ := h.waiting(0.5, store.AggScope{}); len(changes) > 0 {
		t.Errorf("after the promotion: %v", changes)
	}
}

// What is in the period because it got one step further has come all the way, too.
func TestWaitingHasTheWholeJourney(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 800)
	h.deploy("api", "prod", "aaa1111", 780)
	h.pr("2", "Sort orders", "bob", "bbb2222", 700)
	h.deploy("api", "dev", "bbb2222", 690)
	h.pr("3", "Cache prices", "carol", "ccc3333", 30)
	h.deploy("api", "dev", "ccc3333", 20)
	h.deploy("api", "staging", "bbb2222", 10)
	r, err := Changesets(t.Context(), h.st, h.resolver(), pnow.Add(-24*time.Hour), pnow, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddWaiting(t.Context(), h.st, h.resolver(), store.AggScope{}, model.DefaultPreviews, nil); err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, c := range r.Changesets {
		for _, s := range c.Stages {
			when := "unknown"
			if s.Arrived != nil {
				when = fmt.Sprint(pnow.Sub(*s.Arrived).Hours())
			}
			got[short(c.Sha)] = append(got[short(c.Sha)], s.Env+" "+when)
		}
	}
	// What staging got last has been in the others since before the period.
	want := map[string][]string{"aaa1111": {"dev unknown", "prod 780", "staging unknown"}, "bbb2222": {"dev 690", "staging 10"}, "ccc3333": {"dev 20"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

// What the target is ahead of doesn't wait for it, and neither does anything if there is no
// environment before it.
func TestNothingWaits(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 800)
	h.deploy("api", "staging", "aaa1111", 790)
	h.pr("2", "Sort orders", "bob", "bbb2222", 700)
	h.deploy("api", "prod", "bbb2222", 690)
	if changes, absent := h.waiting(24, store.AggScope{}); len(changes)+len(absent) > 0 {
		t.Errorf("prod is ahead: %v, %v", changes, absent)
	}

	h = newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 800)
	h.deploy("api", "prod", "aaa1111", 790)
	if changes, absent := h.waiting(24, store.AggScope{}); len(changes)+len(absent) > 0 {
		t.Errorf("only prod: %v, %v", changes, absent)
	}
}

// Nobody can tell what is in a version from before the ledger, but wtc pending lists what was
// merged since, and the board has to agree.
func TestWaitingForAVersionFromBeforeTheLedger(t *testing.T) {
	const prod, staging = "infrastructure/flux/prod/", "infrastructure/flux/staging/"
	h := overlays{newHistory(t)}
	h.tag("0.6.0", "0aa1111")
	h.tag("0.7.0", "ccc3333")
	h.pr("2", "Sort orders", "bob", "bbb2222", 300, touching("src/orders.go"))
	h.pr("3", "Cache prices", "carol", "ccc3333", 290, touching("src/prices.go"))
	h.bump("aaa0001", "api", "staging", 285, staging+"helmrelease.yaml=0.5.0>0.7.0")
	h.apply("aaa0001", 280, "staging")
	h.bump("aaa0002", "api", "prod", 275, prod+"helmrelease.yaml=0.5.0>0.6.0")
	h.apply("aaa0002", 270, "prod")
	h.pr("4", "Scale prod down", "dave", "ddd4444", 260, touching(prod+"helmrelease.yaml"), func(e *model.Event) { e.Service, e.Env = "api", "prod" })
	h.apply("ddd4444", 250, "prod")

	for _, hours := range []float64{24, 1000} {
		r, err := Changesets(t.Context(), h.st, h.resolver(), pnow.Add(-time.Duration(hours)*time.Hour), pnow, store.AggScope{}, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.AddWaiting(t.Context(), h.st, h.resolver(), store.AggScope{}, model.DefaultPreviews, nil); err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, c := range r.Changesets {
			if sha := short(c.Sha); sha == "bbb2222" || sha == "ccc3333" {
				found++
				if len(c.Replaced) > 0 || !slices.Equal(c.Envs, []string{"staging"}) {
					t.Errorf("%v h: %s is in %v, replaced in %v", hours, sha, c.Envs, c.Replaced)
				}
			}
		}
		if found != 2 {
			t.Errorf("%v h: %d changes wait", hours, found)
		}
	}
}

// The name of a repo can stand for services with names of their own.
func TestAbsentHasNamesThatNothingIsDeployedUnder(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 800)
	h.deploy("api", "prod", "aaa1111", 790)
	h.pr("6", "First version", "erin", "fff6666", 20, func(e *model.Event) { e.Repo, e.Service = "acme/shop", "shop" })
	h.deploy("web", "staging", "fff6666", 10, func(e *model.Event) { e.Repo = "acme/shop" })
	if _, absent := h.waiting(24, store.AggScope{}); !slices.Equal(absent, []string{"shop", "web"}) {
		t.Errorf("absent = %v", absent)
	}
}
