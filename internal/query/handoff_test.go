package query

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func (h history) handoff(hours float64, muts ...func(*HandoffInput)) *HandoffReport {
	h.t.Helper()
	in := HandoffInput{Since: pnow.Add(-time.Duration(hours * float64(time.Hour))), Now: pnow, Previews: model.DefaultPreviews}
	for _, m := range muts {
		m(&in)
	}
	r, err := Handoff(h.t.Context(), h.st, h.resolver(), in)
	if err != nil {
		h.t.Fatal(err)
	}
	// The CLI puts into words what came as JSON.
	var got HandoffReport
	if text, err := json.Marshal(r); err != nil {
		h.t.Fatal(err)
	} else if err := json.Unmarshal(text, &got); err != nil {
		h.t.Fatal(err)
	} else if strings.Contains(string(text), `"payload"`) || strings.Contains(string(text), `"facts"`) {
		h.t.Errorf("there are payloads in\n%s", text)
	}
	return &got
}

// alert puts one into the ledger that began hours ago and lasted some of them, or still fires.
func (h history) alert(title, svc, env string, hours, lasted float64) {
	began := pnow.Add(-time.Duration(hours * float64(time.Hour)))
	h.put(title+began.String(), hours-lasted, model.KindAlert, func(e *model.Event) {
		e.Source, e.Title, e.Service, e.Env, e.Repo, e.Status = model.SourceAlertmanager, title, svc, env, "", model.StatusStarted
		if lasted > 0 {
			ms := time.Duration(lasted * float64(time.Hour)).Milliseconds()
			e.Status, e.DurationMS = model.StatusSucceeded, &ms
		}
	})
}

// shift is what happened to acme in the last 8 hours, and before.
func shift(t *testing.T) history {
	h := newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 60)
	h.pr("2", "Sort orders", "alice", "bbb2222", 40)
	h.pr("3", "Cache prices", "bob", "ccc3333", 20)
	h.pr("4", "Fix the price cache", "bob", "ddd4444", 3)
	h.deploy("api", "prod", "aaa1111", 50)
	h.deploy("api", "prod", "ccc3333", 6)
	h.alert("HighErrorRate: api answers 9% with an error", "api", "prod", 5.8, 0.5)
	h.alert("HighErrorRate: api answers 7% with an error", "api", "prod", 5, 1)
	h.deploy("api", "prod", "aaa1111", 4, rollback, func(e *model.Event) { e.Actor = "dave" })
	h.deploy("api", "prod", "ddd4444", 2)
	h.deploy("api", "staging", "ddd4444", 2.5)
	h.deploy("worker", "prod", "aaa1111", 50)
	h.deploy("worker", "prod", "ddd4444", 1, failed)
	h.deploy("web", "prod", "aaa1111", 50)
	h.alert("DiskFull: 95% of the disk is used", "web", "prod", 30, 0)
	h.put("flux suspend kustomization api", 4.1, model.KindManual, func(e *model.Event) { e.Env, e.Actor = "prod", "dave" })
	return h
}

func TestHandoff(t *testing.T) {
	r := shift(t).handoff(8)
	var alerts []string
	for _, a := range r.Alerts {
		alerts = append(alerts, fmt.Sprintf("%s firing=%v %d× %s", a.Name, a.Firing, a.Times, time.Duration(a.LastedMS)*time.Millisecond))
	}
	if want := []string{"DiskFull firing=true 1× 30h0m0s", "HighErrorRate firing=false 2× 1h30m0s"}; !slices.Equal(alerts, want) {
		t.Errorf("alerts:\n got %q\nwant %q", alerts, want)
	}
	if c := r.Alerts[1].Cause; c == nil || c.Event == nil || c.Event.Deployed == nil || c.Event.Deployed.Title != "Cache prices" {
		t.Errorf("cause of the errors: %+v", c)
	}
	if len(r.Failures) != 1 || r.Failures[0].Event.Service != "worker" || r.Failures[0].Fixed != nil || r.Failures[0].Reason == "" {
		t.Errorf("failures: %+v", r.Failures)
	}
	if len(r.Rollbacks) != 1 || r.Rollbacks[0].From != "sha-ccc3333" || r.Rollbacks[0].Until == nil || r.Rollbacks[0].Until.Deployed.Version != "sha-ddd4444" {
		t.Errorf("rollbacks: %+v", r.Rollbacks)
	}
	if len(r.Envs) != 2 || r.Envs[0].Env != "prod" || r.Envs[1].Env != "staging" || len(r.Envs[1].Changed) != 0 {
		t.Fatalf("envs: %+v", r.Envs)
	}
	prod := r.Envs[0]
	if prod.EnvStats != (EnvStats{Total: 3, Failed: 1}) || prod.Rollbacks != 1 {
		t.Errorf("prod: %+v", prod)
	}
	if len(prod.Changed) != 1 || prod.Changed[0].Current != "sha-aaa1111" || prod.Changed[0].Next != "sha-ddd4444" || prod.Changed[0].Total != 3 {
		t.Errorf("changed in prod: %+v", prod.Changed)
	}
	if len(r.Others) != 1 || r.Others[0].Actor != "dave" {
		t.Errorf("others: %+v", r.Others)
	}
}

func TestHandoffText(t *testing.T) {
	r := shift(t).handoff(8)
	want := `Handoff: Jul 20 04:00 to Jul 20 12:00

Needs a look
- [prod] DiskFull: 95% of the disk is used, firing for 30 h
  No change to prod in the 2 h before.
- [prod] deploy worker sha-ddd4444 failed Jul 20 11:00: Fix the price cache (#4 by bob)
  Why: no DATABASE_URL

prod: 3 deploys, 1 failed, 1 rollback
- api sha-aaa1111 → sha-ddd4444: Fix the price cache (#4 by bob), Cache prices (#3 by bob), Sort orders (#2 by alice)

Also deployed: staging 1

Resolved
- [prod] HighErrorRate: api answers 7% with an error, 2 times, 90 min in all, last at Jul 20 07:00
  Likely cause: deploy api sha-ccc3333, Cache prices (#3 by bob) and 1 more, 60 min before · same environment, same service
- [prod] rollback api sha-aaa1111 by dave, from sha-ccc3333, Jul 20 08:00, replaced by sha-ddd4444 Jul 20 10:00

Other changes
- [prod] flux suspend kustomization api (dave), Jul 20 07:54
`
	if got := r.Text(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	md, slack := r.Markdown(), r.SlackText(false, time.Local)
	for text, wants := range map[string][]string{
		md:    {"# Handoff: ", "\n## Needs a look\n\n- ", "**firing for 30 h**", "[Fix the price cache (#4 by bob)](https://github.com/acme/api/pull/4)"},
		slack: {"*Handoff: ", "\n*Needs a look*\n• [prod] ", "*firing for 30 h*", "<https://github.com/acme/api/pull/4|Fix the price cache (#4 by bob)>"},
	} {
		for _, w := range wants {
			if !strings.Contains(text, w) {
				t.Errorf("%q is missing in\n%s", w, text)
			}
		}
	}
	// An error message can name what a channel shouldn't see.
	const why = "Why: no DATABASE"
	if strings.Contains(slack, why) || !strings.Contains(r.SlackText(true, time.Local), why) || !strings.Contains(md, why) {
		t.Errorf("the reason belongs in all but\n%s", slack)
	}
}

func TestHandoffOfAQuietShift(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 50)
	r := h.handoff(8)
	want := "Handoff: Jul 20 04:00 to Jul 20 12:00\n\nNothing fires, is broken, rolled back or overdue.\n\nNothing was deployed.\n"
	if got := r.Text(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Whoever takes over hears of what is broken for as long as it is.
func TestHandoffNamesWhatIsBroken(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaaaaaa", 30, failed) // long ago
	h.deploy("mail", "prod", "1111111", 30, failed)
	h.deploy("mail", "prod", "2222222", 1)
	h.deploy("cups", "prod", "1111111", 30, failed)
	h.deploy("cups", "prod", "2222222", 20) // repaired before
	h.deploy("jobs", "prod", "3333333", 30, failed)
	h.deploy("jobs", "prod", "4444444", 3, failed) // another version broke as well
	h.deploy("jobs", "prod", "5555555", 1, failed)
	h.deploy("old", "prod", "5555555", 5, failed)
	h.remove("old", "prod", 1)
	h.deploy("eu", "prod", "aaaaaa1", 5, failed, in("prod-eu"))
	h.deploy("eu", "prod", "aaaaaa2", 1, in("prod-us"))
	h.deploy("cart", "prod", "ccccccc", 3, failed)
	h.deploy("cart", "prod", "ccccccc", 2, failed)
	h.deploy("cart", "prod", "ddddddd", 1)
	h.deploy("shop", "prod", "bbb2222", 5, byFlux, failed)
	h.deploy("shop", "prod", "aaa1111", 4, byHand)
	h.deploy("api", "pr-7", "ddddddd", 1, failed)
	nowhere := func(e *model.Event) { e.Service, e.Title = "", "unknown" }
	h.deploy("", "prod", "8888888", 3, failed, nowhere)
	h.deploy("", "prod", "9999999", 2, nowhere) // may be something else
	h.deploy("", "prod", "8888888", 4, failed, nowhere, object("HelmRelease", "proxy"))
	h.deploy("", "prod", "9999999", 2.5, nowhere, object("HelmRelease", "proxy"))
	h.deploy("", "prod", "9999999", 2.2, nowhere, object("HelmRelease", "dns"))
	migration := func(e *model.Event) { e.Source, e.Kind, e.Artifact = model.SourceGeneric, model.KindSchemaChange, "" }
	h.deploy("books", "prod", "1000001", 30, failed, migration)
	h.deploy("books", "prod", "1000002", 1) // no migration
	h.deploy("films", "prod", "1000003", 3, failed, migration)
	h.deploy("films", "prod", "1000004", 1, migration)
	h.deploy("api", "attic", "1000005", 30, failed) // the environment is gone
	h.markGone(store.AggScope{Envs: []string{"attic"}}, 1)
	retried := func(times int, last float64) func(*model.Event) {
		return func(e *model.Event) {
			failed(e)
			e.Title = fmt.Sprintf("upgrade, %d times", times)
			e.Payload = fmt.Sprintf(`{"message":"no","attempts":%d,"last_attempt":%q}`, times, model.FormatTS(pnow.Add(-time.Duration(last*float64(time.Hour)))))
		}
	}
	h.deploy("orders", "prod", "6666666", 30, retried(9, 2)) // rolled back every time
	h.deploy("orders", "prod", "7777777", 29.9, rollback)
	h.deploy("lost", "", "1111111", 3, failed)
	h.deploy("lost", "", "1111111", 2) // in the same environment?
	h.deploy("seen", "prod", "1111111", 20, byFlux, object("HelmRelease", "seen"), failed)
	h.deploy("seen", "prod", "2222222", 15, byHand) // repaired before, too
	h.deploy("maps", "prod", "1111111", 3, failed)
	h.deploy("maps", "prod", "2222222", 2, func(e *model.Event) { e.Status = model.StatusUnknown }) // nobody said that it worked
	h.deploy("tags", "prod", "1111111", 5, failed)
	h.remove("tags", "prod", 4, failed)
	h.deploy("tags", "prod", "2222222", 2)
	h.deploy("bank", "prod", "6666666", 30, retried(9, 2))
	h.deploy("bank", "prod", "7777777", 1)

	var got []string
	for _, f := range h.handoff(8).Failures {
		state := "broken"
		if f.Fixed != nil {
			state = "fixed"
		}
		got = append(got, fmt.Sprintf("%s %s/%s %d× since %.0f until %.0f", state, f.Event.Env, f.Event.Service, f.Times, pnow.Sub(f.Since).Hours(), pnow.Sub(f.Last).Hours()))
	}
	slices.Sort(got)
	want := []string{
		"broken /lost 1× since 3 until 3", "broken prod/ 1× since 3 until 3", "broken prod/api 1× since 30 until 30", "broken prod/books 1× since 30 until 30",
		"broken prod/eu 1× since 5 until 5", "broken prod/jobs 3× since 30 until 1", "broken prod/maps 1× since 3 until 3", "broken prod/orders 9× since 30 until 2",
		"fixed attic/api 1× since 30 until 30", "fixed prod/ 1× since 4 until 4", "fixed prod/bank 9× since 30 until 2", "fixed prod/cart 2× since 3 until 2",
		"fixed prod/films 1× since 3 until 3", "fixed prod/mail 1× since 30 until 30", "fixed prod/old 1× since 5 until 5", "fixed prod/shop 1× since 5 until 5", "fixed prod/tags 1× since 5 until 5",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// What is the case doesn't depend on how long the ledger keeps old events.
func TestHandoffKnowsOldTrouble(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 90)
	h.deploy("api", "prod", "bbb2222", 80, failed)
	h.deploy("web", "prod", "aaa1111", 90)
	h.deploy("web", "prod", "bbb2222", 80)
	h.deploy("web", "prod", "aaa1111", 70, rollback)
	h.alert("DiskFull: 95%", "web", "prod", 60, 0)
	h.alert("DiskFull: 95%", "gone", "prod", 60, 0)
	h.alert("Watchdog: always on", "", "", 60, 0)
	h.remove("gone", "prod", 50)
	h.cleanUp(20)
	r := h.handoff(8)
	if len(r.Failures) != 1 || len(r.Rollbacks) != 1 || len(r.Alerts) != 2 {
		t.Errorf("%d failures, %d rollbacks, %d alerts", len(r.Failures), len(r.Rollbacks), len(r.Alerts))
	}
}

// What is still the case needs a look, whoever brought it about.
func TestHandoffNamesWhatIsNotTheLatest(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 30, byFlux)
	h.deploy("api", "prod", "bbb2222", 10, byFlux)
	h.deploy("api", "prod", "aaa1111", 5, undone)
	managed := func(e *model.Event) { byHand(e); e.Payload = `{"managed_by":"Kustomization/shop/web"}` }
	h.deploy("web", "prod", "aaa1111", 30, byFlux)
	h.deploy("web", "prod", "ccc3333", 4, managed)
	h.deploy("cart", "prod", "aaa1111", 30)
	h.deploy("cart", "prod", "bbb2222", 3, byHand) // no engine there, so that is how it is deployed
	r := h.handoff(8)
	if len(r.Rollbacks) != 1 || r.Rollbacks[0].Until != nil || r.Rollbacks[0].From != "sha-bbb2222" {
		t.Errorf("rollbacks: %+v", r.Rollbacks)
	}
	if len(r.Hotfixes) != 1 || r.Hotfixes[0].Event.Service != "web" || r.Hotfixes[0].Until != nil || r.Hotfixes[0].From != "sha-aaa1111" {
		t.Errorf("hotfixes: %+v", r.Hotfixes)
	}
	text := r.Text()
	needs, _, _ := strings.Cut(text, "\nprod: ")
	for _, want := range []string{"rollback api sha-aaa1111, from sha-bbb2222, Jul 20 07:00", "deploy web sha-ccc3333, from sha-aaa1111, Jul 20 08:00\n  By hand: Flux puts its own version back unless git has this one"} {
		if !strings.Contains(needs, want) {
			t.Errorf("%q is missing in\n%s", want, text)
		}
	}
	h.deploy("web", "prod", "aaa1111", 3.9, byFlux)
	if r = h.handoff(8); r.Hotfixes[0].Until == nil {
		t.Errorf("Flux undid it: %+v", r.Hotfixes)
	}
	h = newHistory(t)
	h.deploy("api", "prod", "aaa1111", 30)
	h.deploy("api", "prod", "bbb2222", 10)
	h.deploy("api", "prod", "aaa1111", 5, rollback, failed)
	if r = h.handoff(8); len(r.Rollbacks) != 0 || len(r.Failures) != 1 || r.Envs[0].Rollbacks != 1 {
		t.Errorf("a rollback that failed: %+v", r)
	}
}

// Helm goes back by itself when an upgrade fails. That is one thing to look at.
func TestHandoffJoinsAFailureWithItsRollback(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 30)
	h.deploy("api", "prod", "bbb2222", 3, failed)
	h.deploy("api", "prod", "aaa1111", 2.9, rollback)
	h.deploy("web", "prod", "aaa1111", 30)
	h.deploy("web", "prod", "bbb2222", 3, failed)
	h.deploy("web", "prod", "aaa1111", 2.9, rollback)
	h.deploy("web", "prod", "ccc3333", 1)
	h.deploy("cart", "prod", "bbb2222", 3, failed)
	h.deploy("cart", "prod", "ccc3333", 1)
	r := h.handoff(8)
	var got []string
	for _, f := range r.Failures {
		state := ""
		if f.RolledBack != nil {
			state = " back to " + f.RolledBack.Deployed.Version
		}
		got = append(got, fmt.Sprint(f.Event.Service, state, " ", f.Fixed != nil))
	}
	if want := "api back to sha-aaa1111 false, web true, cart true"; strings.Join(got, ", ") != want {
		t.Errorf("got %q, want %s", got, want)
	}
	if len(r.Rollbacks) != 1 || r.Rollbacks[0].Event.Service != "web" {
		t.Errorf("rollbacks: %+v", r.Rollbacks)
	}
	needs, rest, _ := strings.Cut(r.Text(), "\nprod: ")
	if want := "Needs a look\n- [prod] deploy api sha-bbb2222 failed Jul 20 09:00, rolled back to sha-aaa1111 Jul 20 09:06: broken\n  Why: no DATABASE_URL\n"; !strings.HasSuffix(needs, want) {
		t.Errorf("got\n%s\nwant\n%s", needs, want)
	}
	for _, want := range []string{
		"- [prod] deploy web sha-bbb2222 failed Jul 20 09:00, sha-aaa1111 works since Jul 20 09:06: broken\n",
		"- [prod] rollback web sha-aaa1111, Jul 20 09:06, replaced by sha-ccc3333 Jul 20 11:00\n",
	} {
		if !strings.Contains(rest, want) {
			t.Errorf("%q is missing in\n%s", want, rest)
		}
	}
}

func TestHandoffSaysWhatIsDifferent(t *testing.T) {
	h := newHistory(t)
	was := func(e *model.Event) { e.Title = "Kustomization prod/x: " + model.AlreadyRunning }
	h.pr("1", "List orders", "alice", "aaa1111", 60)
	h.pr("2", "Sort orders", "alice", "bbb2222", 40)
	h.deploy("back", "prod", "bbb2222", 30)
	h.deploy("back", "prod", "aaa1111", 5)
	h.deploy("same", "prod", "aaa1111", 30)
	h.deploy("same", "prod", "bbb2222", 5)
	h.deploy("same", "prod", "aaa1111", 4)
	h.deploy("fresh", "prod", "bbb2222", 3)
	h.deploy("there", "prod", "aaa1111", 7, was)
	h.deploy("fresh", "dev", "aaa1111", 7, was) // that is another environment
	h.deploy("api", "staging", "bbb2222", 2)
	h.deploy("moved", "prod", "aaa1111", 7, was)
	h.deploy("moved", "prod", "bbb2222", 2)
	h.deploy("api", "eu-west", "bbb2222", 2) // not a stage that wtc knows
	h.deploy("api", "dev", "bbb2222", 2)

	r := h.handoff(8)
	var got []string
	for _, env := range r.Envs {
		for _, s := range env.Changed {
			got = append(got, fmt.Sprintf("%s/%s %s>%s back=%v", env.Env, s.Service, s.Current, s.Next, s.Back))
		}
	}
	want := []string{
		"prod/back sha-bbb2222>sha-aaa1111 back=true", "prod/fresh >sha-bbb2222 back=false",
		"prod/moved sha-aaa1111>sha-bbb2222 back=false", "eu-west/api >sha-bbb2222 back=false",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	text := r.Text()
	for _, want := range []string{
		"- back sha-bbb2222 → sha-aaa1111, an older version, without: Sort orders (#2 by alice)\n",
		"- fresh sha-bbb2222, no version known before: Sort orders (#2 by alice)\n",
		"\nprod: 5 deploys\n",
		"\nAlso deployed: staging 1, dev 1\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in\n%s", want, text)
		}
	}
	if r := h.handoff(8, func(in *HandoffInput) { in.EnvOrder = []string{"prod", "dev"} }); r.Envs[0].Env != "dev" || len(r.Envs[0].Changed) != 1 {
		t.Errorf("where changes head to dev: %+v", r.Envs)
	}
}

// Nobody knows how long an alert fired that somebody ended by hand.
func TestHandoffOfAlertsEndedByHand(t *testing.T) {
	h := newHistory(t)
	lost := func(title string, hours, lasted float64, end func(*model.Event)) {
		h.alert(title, "db", "prod", hours, lasted)
		if end == nil {
			return
		}
		h.put(title+pnow.Add(-time.Duration(hours*float64(time.Hour))).String(), hours, model.KindAlert, func(e *model.Event) {
			e.Service, e.Env, e.Title = "db", "prod", title
			end(e)
		})
	}
	unknown := func(e *model.Event) { e.EndByHand("ana", time.Time{}) }
	lost("DiskFull", 6, 0, unknown)
	lost("QueueBacklog", 5, 0, func(e *model.Event) { e.EndByHand("ana", pnow.Add(-4*time.Hour)) })
	lost("HighErrorRate", 4, 0, unknown)
	lost("HighErrorRate", 3, 0.5, nil)
	r := h.handoff(8)
	_, got, _ := strings.Cut(r.Text(), "\nResolved\n")
	for _, want := range []string{
		"- [prod] DiskFull, began Jul 20 06:00, nobody knows when it ended\n",
		"- [prod] QueueBacklog, lasted 60 min, Jul 20 07:00\n",
		"- [prod] HighErrorRate, 2 times, 30 min or more in all, last at Jul 20 09:00\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing in\n%s", want, got)
		}
	}
	for _, a := range r.Alerts {
		if a.Unsure != (a.Name != "QueueBacklog") {
			t.Errorf("%s: unsure %v", a.Name, a.Unsure)
		}
	}
}

// The rest of what a list can say.
func TestHandoffWords(t *testing.T) {
	h := newHistory(t)
	h.alert("DiskFull: 91%", "db", "prod", 7, 1) // nothing changed before
	h.alert("DiskFull: 95%", "db", "prod", 1.5, 0)
	h.alert("DiskFull: 80%", "db", "staging", 4, 1)
	h.alert("QueueBacklog", "queue", "prod", 6, 0.5)
	h.deploy("api", "prod", "aaa1111", 30, byHand)
	h.deploy("api", "prod", "bbb2222", 20, failed, func(e *model.Event) {
		e.Title, e.Payload = "upgrade api, 3 times", `{"message":"timeout","attempts":3,"last_attempt":"`+model.FormatTS(pnow.Add(-7*time.Hour))+`"}`
	})
	h.deploy("web", "prod", "bbb2222", 6.5, failed)
	h.remove("web", "prod", 5)
	h.deploy("jobs", "prod", "aaa1111", 30)
	h.deploy("jobs", "prod", "bbb2222", 6, failed)
	h.deploy("jobs", "prod", "ccc3333", 5)
	h.deploy("jobs", "prod", "aaa1111", 4, rollback) // that has nothing to do with the failure
	h.deploy("cart", "prod", "bbb2222", 30)
	h.deploy("cart", "prod", "aaa1111", 7, rollback)
	h.remove("cart", "prod", 6)
	h.deploy("mail", "prod", "bbb2222", 30)
	h.deploy("mail", "prod", "aaa1111", 7.5, rollback)
	h.deploy("mail", "prod", "ccc3333", 1, failed) // didn't replace it
	h.deploy("blog", "prod", "bbb2222", 30)
	h.deploy("blog", "prod", "aaa1111", 20, rollback, object("HelmRelease", "blog"))
	h.deploy("blog", "prod", "ccc3333", 10, byHand) // replaced it before
	h.put("drift", 1, model.KindManual, func(e *model.Event) { e.Source, e.Env, e.Actor = model.SourceFlux, "prod", "flux" })
	r := h.handoff(8)
	var order []string
	for _, f := range r.Failures {
		order = append(order, f.Event.Service)
	}
	for _, d := range r.Rollbacks {
		order = append(order, "back "+d.Event.Service)
	}
	if want := []string{"mail", "api", "jobs", "web", "back jobs", "back mail", "back cart"}; !slices.Equal(order, want) {
		t.Errorf("got %q, want %q", order, want)
	}
	got := r.Text()
	want := `Handoff: Jul 20 04:00 to Jul 20 12:00

Needs a look
- [prod] DiskFull: 95%, firing for 90 min, 2 times by now
  No change to prod in the 2 h before.
- [prod] deploy mail sha-ccc3333 failed Jul 20 11:00: broken
  Why: no DATABASE_URL
- [prod] deploy api sha-bbb2222 failed 3 times since Jul 19 16:00, last at Jul 20 05:00: upgrade api
  Why: timeout
- [prod] rollback jobs sha-aaa1111, from sha-ccc3333, Jul 20 08:00
- [prod] rollback mail sha-aaa1111, from sha-bbb2222, Jul 20 04:30

`
	if !strings.HasPrefix(got, want) {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	_, got, _ = strings.Cut(got, "\nResolved\n")
	want = `- [staging] DiskFull: 80%, lasted 60 min, Jul 20 08:00
- [prod] QueueBacklog, lasted 30 min, Jul 20 06:00
  Likely cause: deploy jobs sha-bbb2222, broken, failed less than a minute before · same environment
- [prod] deploy jobs sha-bbb2222 failed Jul 20 06:00, sha-ccc3333 works since Jul 20 07:00: broken
- [prod] deploy web sha-bbb2222 failed Jul 20 05:30, removed Jul 20 07:00: broken
- [prod] rollback cart sha-aaa1111, from sha-bbb2222, Jul 20 05:00, removed Jul 20 06:00

Other changes
- [prod] drift, Jul 20 11:00
- [prod] remove web from prod, Jul 20 07:00
- [prod] remove cart from prod, Jul 20 06:00

First seen: db, queue, web
`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestHandoffStep(t *testing.T) {
	change := func(number string, migrations ...string) PendingChange {
		return PendingChange{Number: number, Title: "Change", Actor: "bob", Migrations: migrations}
	}
	step := func(mut func(*HandoffService)) HandoffService {
		s := HandoffService{PendingService: PendingService{Service: "api", Current: "1", Next: "2", Complete: true}}
		s.Deploy.Deployed = &model.Deployed{Version: "2", Number: "#9", Title: "Newest"}
		mut(&s)
		return s
	}
	list := func(changes ...PendingChange) func(*HandoffService) {
		return func(s *HandoffService) { s.Changes, s.Total = changes, len(changes) }
	}
	for name, tt := range map[string]struct {
		step HandoffService
		want string
	}{
		"nothing known": {step(func(s *HandoffService) { s.Deploy.Deployed = nil }), "api 1 → 2"},
		"no list":       {step(func(*HandoffService) {}), "api 1 → 2: Newest (#9)"},
		"first there":   {step(func(s *HandoffService) { s.Current, s.Complete = "", false }), "api 2, no version known before: Newest (#9)"},
		"many":          {step(list(change("#5"), change("#4"), change("#3"), change("#2"))), "api 1 → 2: Change (#5 by bob), Change (#4 by bob), Change (#3 by bob), 1 more"},
		"maybe more": {step(func(s *HandoffService) { list(change("#5"))(s); s.Complete = false }),
			"api 1 → 2: Change (#5 by bob), maybe more"},
		"migration": {step(list(change("#5", "0042_add_orders"))), "api 1 → 2: Change (#5 by bob, migration 0042_add_orders)"},
		"back":      {step(func(s *HandoffService) { list(change("#5"))(s); s.Back = true }), "api 1 → 2, an older version, without: Change (#5 by bob)"},
		"back, but to what": {step(func(s *HandoffService) { s.Back = true }),
			"api 1 → 2, an older version: Newest (#9)"},
	} {
		if got := (&handoffWriter{m: Plain}).step(tt.step); got != tt.want {
			t.Errorf("%s: got %q, want %q", name, got, tt.want)
		}
	}
}

func TestHandoffScope(t *testing.T) {
	h := shift(t)
	in := func(scope store.AggScope) *HandoffReport {
		return h.handoff(8, func(in *HandoffInput) { in.Scope = scope })
	}
	r := in(store.AggScope{Envs: []string{"staging"}})
	if len(r.Alerts)+len(r.Failures)+len(r.Rollbacks)+len(r.Others) != 0 || len(r.Envs) != 1 || len(r.Envs[0].Changed) != 1 {
		t.Errorf("staging, which was asked for by name: %+v", r)
	}
	r = in(store.AggScope{Services: []string{"web"}})
	if len(r.Alerts) != 1 || !r.Alerts[0].Firing || len(r.Failures)+len(r.Rollbacks)+len(r.Envs)+len(r.Others) != 0 {
		t.Errorf("web: %+v", r)
	}
	h.deploy("mail", "prod", "aaa1111", 50, failed)
	h.deploy("fresh", "prod", "aaa1111", 1)
	r = in(store.AggScope{Services: []string{"api"}, Envs: []string{"prod"}})
	if len(r.Alerts) != 1 || len(r.Failures) != 0 || len(r.Rollbacks) != 1 || len(r.Envs) != 1 || len(r.Envs[0].Changed) != 1 || len(r.NewServices) != 0 {
		t.Errorf("api: %+v", r)
	}
}

func TestHandoffListsOtherChanges(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaaaaaa", 3)
	h.remove("api", "prod", 2)
	for i, kind := range []model.Kind{model.KindSchemaChange, model.KindInfraChange, model.KindConfigChange, model.KindMerge, model.KindBuild} {
		h.put(string(kind), 1+float64(i)/10, kind, func(e *model.Event) { e.Env, e.Service = "prod", "api" })
	}
	h.put("in a preview", 1, model.KindManual, func(e *model.Event) { e.Env = "pr-12" })
	h.put("nobody knows where", 1, model.KindManual, nil)
	h.deploy("web", "prod", "aaa1111", 30)
	h.put("a failed plan", 1, model.KindInfraChange, func(e *model.Event) { e.Env, e.Status = "prod", model.StatusFailed })
	r := h.handoff(8)
	var got []string
	for _, e := range r.Others {
		got = append(got, string(e.Kind))
		if e.Payload != "" {
			t.Errorf("%s has its payload", e.Title)
		}
	}
	slices.Sort(got)
	if want := []string{"config_change", "infra_change", "infra_change", "manual", "removal", "schema_change"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if r.Unmapped != 1 || !slices.Equal(r.NewServices, []string{"api"}) {
		t.Errorf("%d unmapped, new: %q", r.Unmapped, r.NewServices)
	}
	text := r.Text()
	for _, want := range []string{"] a failed plan, failed Jul 20 11:00\n", "First seen: api\n", "1 event has no environment, see wtc doctor\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in\n%s", want, text)
		}
	}
}

func TestHandoffSumsUpPreviews(t *testing.T) {
	h := newHistory(t)
	h.deploy("shop", "prod", "aaa1111", 1)
	h.deploy("shop", "pr-12", "bbb2222", 1)
	h.deploy("shop", "pr-13", "ccc3333", 1, failed)
	h.deploy("shop", "pr-14", "ccc3333", 20, failed)
	h.alert("HighErrorRate", "shop", "pr-13", 1, 0)
	h.remove("shop", "pr-12", 0.5)
	r := h.handoff(8)
	if len(r.Envs) != 1 || len(r.Failures)+len(r.Alerts)+len(r.Others) != 0 || r.Previews != (EnvStats{Total: 2, Failed: 1}) {
		t.Errorf("%+v", r)
	}
	if text := r.Text(); !strings.Contains(text, "\nAlso deployed: previews 2 (1 failed)\n") || strings.Contains(text, "pr-1") {
		t.Error(text)
	}
}

// Somebody who asks for a preview wants to hear about it.
func TestHandoffOfOnePreview(t *testing.T) {
	h := newHistory(t)
	h.deploy("shop", "pr-12", "bbb2222", 1, failed)
	h.deploy("shop", "pr-13", "bbb2222", 1, failed)
	h.alert("HighErrorRate", "shop", "pr-12", 1, 0)
	r := h.handoff(8, func(in *HandoffInput) { in.Scope.Envs = []string{"pr-12"} })
	if len(r.Failures) != 1 || len(r.Alerts) != 1 || len(r.Envs) != 1 || r.Previews.Total != 0 {
		t.Errorf("%+v", r)
	}
}

// A busy window holds more events than one page of a listing, and more than a message
// should.
func TestHandoffOfABusyWindow(t *testing.T) {
	h := newHistory(t)
	for i := range 600 {
		h.put(fmt.Sprintf("restart %d", i), 1+float64(i)/600, model.KindManual, func(e *model.Event) { e.Env = "prod" })
	}
	h.put("goose up", 1, model.KindSchemaChange, func(e *model.Event) { e.Env, e.Status = "prod", model.StatusFailed })
	r := h.handoff(8)
	if len(r.Others) != handoffMaxOthers || r.MoreOthers != 600-handoffMaxOthers {
		t.Errorf("%d and %d more", len(r.Others), r.MoreOthers)
	}
	for _, e := range r.Others {
		if e.Kind == model.KindSchemaChange {
			t.Errorf("it is among the failures: %s", e.Title)
		}
	}
	if text := r.SlackText(true, time.Local); strings.Count(text, "restart") != 10 || !strings.Contains(text, "• and 590 more\n") {
		t.Error(text)
	}
}

// In its first days, wtc hasn't seen anything before, which is no news about the services.
func TestHandoffOfAYoungLedger(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaa1111", 6)
	h.deploy("web", "prod", "bbb2222", 5)
	if r := h.handoff(8); len(r.NewServices) != 0 || strings.Contains(r.Text(), "First seen") {
		t.Errorf("new: %q, although the ledger began after the period", r.NewServices)
	}
	h.deploy("api", "prod", "bbb2222", 4)
	api := h.handoff(8).Envs[0].Changed[0]
	if want := []string{"no version from before this period is known"}; api.Service != "api" || !slices.Equal(api.Notes, want) {
		t.Errorf("%s: %q, want %q, since there was an earlier deploy", api.Service, api.Notes, want)
	}
	if r := h.handoff(5.5); !slices.Equal(r.NewServices, []string{"web"}) {
		t.Errorf("new: %q, want web", r.NewServices)
	}
}

// A deploy that leaves the version as it is changed something, too.
func TestHandoffNamesDeploysOfTheSameVersion(t *testing.T) {
	h := overlays{newHistory(t)}
	apply := func(svc, sha string, hours float64, muts ...func(*model.Event)) {
		title := titled(fmt.Sprintf("Kustomization shop/%s: Deployment %s configured", svc, svc))
		h.deploy(svc, "prod", sha, hours, append([]func(*model.Event){manifests(sha), title}, muts...)...)
	}
	h.pr("1", "List orders", "alice", "aaa1111", 60)
	h.pr("2", "Sort orders", "alice", "bbb2222", 20)
	h.bump("fff0001", "api", "prod", 52, "api/prod.yaml=sha-0000000>sha-aaa1111")
	h.bump("fff0002", "web", "prod", 51, "web/prod.yaml=sha-0000000>sha-aaa1111")
	apply("api", "fff0002", 50)
	apply("web", "fff0002", 50)
	h.pr("7", "Two replicas", "bob", "ccc3333", 7)
	apply("api", "ccc3333", 6.9)
	apply("web", "ccc3333", 6.8)
	h.pr("8", "More memory", "bob", "ddd4444", 6)
	apply("web", "ddd4444", 5.9)
	apply("web", "bbb2222", 5.7) // its manifests come before its image, which is in another list
	h.bump("fff0003", "web", "prod", 5.5, "web/prod.yaml=sha-aaa1111>sha-bbb2222")
	apply("web", "fff0003", 5) // a new version
	// These are in other lists.
	apply("api", "fff0003", 4.5, func(e *model.Event) { e.Status = model.StatusFailed })
	apply("api", "fff0003", 4.4)
	h.deploy("api", "prod", "aaa1111", 3, rollback, titled("back to what runs"))
	apply("api", "fff0003", 2.5)
	// The title says more than the change.
	apply("api", "fff0003", 2, titled("Kustomization shop/api: "+model.PutBack))
	apply("api", "fff0003", 1, titled("Kustomization shop/api: "+model.PutBack))

	env := h.handoff(8).Envs[0]
	var got []string
	for _, c := range env.SameVersion {
		got = append(got, strings.Join(c.Services, "+")+": "+c.Deploy.Headline())
	}
	want := []string{"api: Kustomization shop/api: " + model.PutBack, "web: More memory (#8 by bob)", "api+web: Two replicas (#7 by bob)"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if len(env.Changed) != 1 || env.Changed[0].Service != "web" {
		t.Errorf("changed: %+v", env.Changed)
	}
	text := h.handoff(8).Text()
	for _, want := range []string{"\nWithout a new version:\n- api: ", "\n- web: More memory (#8 by bob)\n", "\n- api, web: Two replicas (#7 by bob)\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if env := h.handoff(3.5).Envs[0]; len(env.Changed) != 0 || len(env.SameVersion) != 1 {
		t.Errorf("nothing new: %+v", env)
	}
	if text := h.handoff(3.5).Text(); !strings.Contains(text, "The same versions run as before.\n\nWithout") {
		t.Errorf("in\n%s", text)
	}
}
