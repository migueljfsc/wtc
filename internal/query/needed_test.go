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

// cleanUp deletes what is older than some hours, as far as nothing needs it.
func (h history) cleanUp(hours float64) {
	h.t.Helper()
	before := pnow.Add(-time.Duration(hours * float64(time.Hour)))
	needed, err := Needed(h.t.Context(), h.st, before)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.st.Retain(h.t.Context(), before.Add(time.Hour), time.Hour, 0, model.DefaultPreviews, needed); err != nil {
		h.t.Fatal(err)
	}
}

// titles are what is left in the ledger, sorted.
func (h history) titles() []string {
	h.t.Helper()
	events, _, err := h.st.ListEvents(h.t.Context(), store.Filter{Limit: 500, Kinds: []string{
		"deploy", "rollback", "removal", "schema_change", "infra_change", "merge", "push", "build", "reconcile", "alert"}})
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, e := range events {
		out = append(out, e.Title)
	}
	slices.Sort(out)
	return out
}

// now is all that wtc says about the present.
func (h history) now() string {
	h.t.Helper()
	m, err := VersionMatrix(h.t.Context(), h.st, h.resolver(), nil, time.Time{}, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		h.t.Fatal(err)
	}
	// Without the environments that nothing was ever deployed to.
	m.Envs = slices.DeleteFunc(m.Envs, func(env string) bool {
		return !slices.ContainsFunc(m.Services, func(r MatrixRow) bool { _, there := r.Cells[env]; return there })
	})
	out := []any{m}
	for _, a := range m.Envs {
		for _, b := range m.Envs {
			d, err := Diff(h.t.Context(), h.st, h.resolver(), a, b, time.Time{}, store.AggScope{})
			if err != nil {
				h.t.Fatal(err)
			}
			out = append(out, d)
		}
	}
	text, err := json.MarshalIndent(out, "", " ")
	if err != nil {
		h.t.Fatal(err)
	}
	return string(text)
}

// age lets a ledger get older than what is kept, one event after the other. wtc must
// say the same of the present all the time, and of what is deployed next.
func (h history) age() {
	h.t.Helper()
	events, _, err := h.st.ListEvents(h.t.Context(), store.Filter{Limit: 500})
	if err != nil {
		h.t.Fatal(err)
	}
	want := h.now()
	for _, e := range slices.Backward(events) { // oldest first
		h.cleanUp(pnow.Sub(e.TS).Hours() - 0.001)
		if got := h.now(); got != want {
			h.t.Fatalf("after %q got too old:\n%s", e.Title, firstChange(want, got))
		}
	}
}

func firstChange(want, got string) string {
	a, b := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return "- " + a[i] + "\n+ " + b[i]
		}
	}
	return fmt.Sprintf("%d lines, now %d", len(a), len(b))
}

func object(kind, name string) func(*model.Event) {
	return func(e *model.Event) {
		e.Namespace = "shop"
		e.Facts = fmt.Sprintf(`{"facts":{"object_kind":%q,"object_name":%q,"namespace":"shop"}}`, kind, name)
	}
}

func TestCleanUp(t *testing.T) {
	h := newHistory(t)
	add := func(name string, hours float64, kind model.Kind, svc, env string, muts ...func(*model.Event)) {
		h.put(name, hours, kind, func(e *model.Event) {
			e.Service, e.Env, e.Artifact = svc, env, "acme/"+svc+":"+name
			for _, m := range muts {
				m(e)
			}
		})
	}
	const deploy, rollback, removal, migration = model.KindDeploy, model.KindRollback, model.KindRemoval, model.KindSchemaChange

	failed := func(e *model.Event) { e.Status = model.StatusFailed }

	add("replaced", 90, deploy, "api", "prod")
	add("runs", 80, deploy, "api", "prod")
	add("runs in staging", 85, deploy, "api", "staging")
	add("runs in eu", 84, deploy, "web", "prod", onCluster("eu"))
	add("runs in us", 83, deploy, "web", "prod", onCluster("us"))
	add("runs next to its cache", 82, deploy, "shop", "prod", object("HelmRelease", "shop"))
	add("runs as a cache", 81, deploy, "shop", "prod", object("HelmRelease", "shop-cache"))
	add("was removed", 80, deploy, "old", "prod")
	add("removal", 79, removal, "old", "prod")
	add("was removed lately", 80, deploy, "older", "prod")
	add("late removal", 1, removal, "older", "prod")
	add("back since", 78, deploy, "back", "prod")
	add("removal of the one before", 79, removal, "back", "prod")
	add("a failed removal", 70, removal, "api", "prod", failed)
	add("runs by hand", 77, deploy, "", "prod")
	add("who knows where", 77, deploy, "api", "")
	add("a preview", 77, deploy, "api", "pr-12")
	add("a failed preview", 77, deploy, "api", "pr-13", failed)

	add("was fixed", 86, deploy, "api", "prod", failed)
	add("never worked", 76, deploy, "jobs", "prod", failed)
	add("worked until", 77, deploy, "mail", "prod")
	add("broken since", 76, deploy, "mail", "prod", func(e *model.Event) { e.Status = model.StatusDegraded })
	add("was rolled back", 76, deploy, "cart", "prod", failed)
	add("rolled back", 75, rollback, "cart", "prod")
	add("never finished", 76, deploy, "stuck", "prod", func(e *model.Event) { e.Status = model.StatusStarted })

	add("migration", 75, migration, "api", "prod")
	add("failing migration", 74, migration, "api", "prod", failed)
	add("fixed migration", 74, migration, "web", "prod", failed)
	add("migration since", 73, migration, "web", "prod")
	add("terraform", 74, model.KindInfraChange, "network", "prod", failed)
	add("a build", 74, model.KindBuild, "api", "")
	add("a merge", 74, model.KindMerge, "api", "prod")
	add("an alert", 74, model.KindAlert, "api", "prod")

	add("recent", 2, deploy, "new", "prod")
	h.cleanUp(10)
	want := []string{
		"runs", "runs in staging", "runs in eu", "runs in us", "runs next to its cache", "runs as a cache", "back since",
		"never worked", "worked until", "broken since", "failing migration",
		"late removal", "recent", "rolled back",
	}
	slices.Sort(want)
	if got := h.titles(); !slices.Equal(got, want) {
		t.Errorf("left are\n%q, want\n%q", got, want)
	}

	// What took their place meanwhile.
	add("the next", 5, deploy, "api", "prod")
	add("works again", 5, deploy, "mail", "prod")
	add("the next migration", 5, migration, "api", "prod")
	h.cleanUp(4)
	got := h.titles()
	for _, gone := range []string{"runs", "worked until", "broken since", "failing migration"} {
		if slices.Contains(got, gone) {
			t.Errorf("%q is still there", gone)
		}
	}
	for _, there := range []string{"the next", "works again", "runs in staging", "never worked"} {
		if !slices.Contains(got, there) {
			t.Errorf("%q is gone", there)
		}
	}
}

// Flux names no image, only a commit. The pull request that set it can be much older.
func TestCleanUpKeepsImages(t *testing.T) {
	o := overlays{newHistory(t)}
	for n := range 20 { // promotions to prod that others followed
		o.bump(fmt.Sprintf("a%02d0000", n), "api", "prod", 99-float64(n), fmt.Sprintf("%s=1.%d>1.%d", prodFile, n, n+1))
	}
	o.bump("bbb2222", "web", "prod", 60, "web.yaml=6>7")
	o.commit("ccc3333", 50)
	o.commit("ddd4444", 40)
	o.applyTo("ddd4444", 39, "api/prod", "web/prod")
	o.commit("eee5555", 5)
	o.applyTo("eee5555", 4, "api/prod")
	o.cleanUp(10)
	want := []string{"apiprodeee55554h0m0s", "bump a190000", "bump bbb2222", "commit ddd4444", "commit eee5555", "webprodddd444439h0m0s"}
	if got := o.titles(); !slices.Equal(got, want) {
		t.Errorf("left are\n%q, want\n%q", got, want)
	}
	if got := o.running(t); got["api/prod"] != "1.20" || got["web/prod"] != "7" {
		t.Errorf("%v", got)
	}
}

// An automation that goes by another name moved on from this tag, so nobody knows.
func TestCleanUpKeepsDoubts(t *testing.T) {
	o := overlays{newHistory(t)}
	automation := func(old, next string, hours float64) {
		o.put("automation "+next, hours, model.KindPush, func(e *model.Event) {
			e.Source, e.Repo, e.Service, e.Ref = model.SourceFlux, "", "images", sha40("c0"+next[:1]+"3333")
			e.Payload = `{"image_bumps":[{"old":"` + old + `","new":"` + next + `"}]}`
		})
	}
	o.bump("aaa1111", "api", "prod", 9, prodFile+"=1.0>1.1")
	automation("1.1", "1.2", 8)
	automation("1.2", "1.3", 7)
	automation("1.3", "2.0", 6)
	o.commit("ddd4444", 5)
	o.apply("ddd4444", 4, "prod")
	if got := o.running(t)["api/prod"]; got != "" {
		t.Fatalf("runs %q", got)
	}
	o.age()
	if got := o.titles(); slices.Contains(got, "automation 2.0") || !slices.Contains(got, "automation 1.2") {
		t.Errorf("left are %q", got)
	}
}

// Something came after the last known tag, and leaves it open what prod runs.
func TestCleanUpKeepsWhatIsOpen(t *testing.T) {
	for name, change := range map[string]func(overlays){
		"whose tag it is":     func(o overlays) { o.bump("bbb2222", "", "prod", 8, prodFile+"=5>6") },
		"which image it is":   func(o overlays) { o.bump("bbb2222", "api", "prod", 8, prodFile+"=1.1>1.2", prodFile+"=v4>v5") },
		"where it was set":    func(o overlays) { o.bump("bbb2222", "api", "", 8, "k.yaml=1.1>1.2") },
		"what the file means": func(o overlays) { o.bump("bbb2222", "api", "prod", 8) },
	} {
		t.Run(name, func(t *testing.T) {
			o := overlays{newHistory(t)}
			o.bump("aaa1111", "api", "prod", 9, prodFile+"=1.0>1.1")
			o.applyTo("aaa1111", 8.9, "web/prod") // which keeps this one
			change(o)
			o.commit("ccc3333", 7)
			o.applyTo("ccc3333", 6, "api/prod")
			if got := o.running(t)["api/prod"]; got != "" {
				t.Fatalf("runs %q", got)
			}
			o.age()
		})
	}
}

// Flux was suspended in prod, and applies months later what was merged meanwhile.
func TestCleanUpKeepsTheNextImage(t *testing.T) {
	o := overlays{newHistory(t)}
	o.bump("aaa1111", "api", "prod", 90, prodFile+"=1.0>1.1")
	o.applyTo("aaa1111", 89, "api/prod")
	o.bump("bbb2222", "api", "prod", 80, prodFile+"=1.1>1.2")
	o.put("other", 75, model.KindMerge, func(e *model.Event) {
		e.Repo, e.Ref, e.Env, e.Payload = "acme/other", sha40("eee5555"), "prod", `{"image_bumps":[{"old":"1","new":"2"}]}`
	})
	o.bump("ddd4444", "api", "dev", 70, devFile+"=1.2>1.3")
	o.cleanUp(10)
	if got := o.running(t)["api/prod"]; got != "1.1" {
		t.Errorf("runs %q", got)
	}
	o.commit("ccc3333", 5)
	o.applyTo("ccc3333", 4, "api/prod")
	if got := o.running(t)["api/prod"]; got != "1.2" {
		t.Errorf("then runs %q", got)
	}
}

// The chart is in another repo than the values, and either can set the tag.
func TestCleanUpKeepsWhatTheChartSets(t *testing.T) {
	o := charted(t)
	if got := o.running(t)["api/prod"]; got != "2-aaaaaaa" {
		t.Fatalf("runs %q", got)
	}
	o.put("a tag in the chart", 20, model.KindMerge, func(e *model.Event) {
		e.Ref, e.Env, e.Payload = sha40("eeeeeee"), "prod", `{"image_bumps":[{"file":"values.yaml","old":"8","new":"9"}]}`
	})
	o.cleanUp(10)
	if got := o.running(t)["api/prod"]; got != "2-aaaaaaa" {
		t.Errorf("runs %q", got)
	}
	o.commit("fffffff", 5)
	o.deploy("api", "prod", "x", 4, gitChart("fffffff", "d1d1d1d", "fffffff"))
	if got := o.running(t)["api/prod"]; got != "" {
		t.Errorf("then runs %q, although nobody knows whose tag that was", got)
	}
}

// The service lives next to its manifests, and prod is far behind.
func TestPendingAfterCleanUp(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "login", "ana", "aaaaaaa", 100)
	h.deploy("api", "prod", "", 99, manifests("aaaaaaa"))
	h.pr("2", "logout", "ana", "bbbbbbb", 60)
	h.pr("3", "search", "ana", "ccccccc", 5)
	h.deploy("api", "staging", "", 4, manifests("ccccccc"))
	h.cleanUp(200) // nothing is that old
	if s := h.only(); !s.Complete || !slices.Equal(numbers(s), []string{"#3", "#2"}) || len(s.Notes) != 0 {
		t.Errorf("before: %+v", s)
	}
	h.cleanUp(50)
	if s := h.only(); s.Complete || !slices.Equal(numbers(s), []string{"#3"}) || !slices.Equal(s.Notes, []string{"changes from before " + pnow.Add(-50*time.Hour).Local().Format("2006-01-02") + " are deleted, so there may be more"}) {
		t.Errorf("after: %+v", s)
	}
	if r := h.about("apiprod99h0m0s"); r.Previous != nil || !slices.Equal(r.Brought.Notes, []string{"no earlier deploy to prod is known"}) {
		t.Errorf("%+v", r.Brought)
	}

	h.deploy("api", "prod", "", 4.6, manifests("ccccccc"))
	h.deploy("api", "staging", "", 3.9, manifests("aaaaaaa"))
	if s := h.only(); !s.Back || s.Complete || len(s.Notes) != 1 {
		t.Errorf("staging went back: %+v", s)
	}

	h.pr("4", "sort", "ana", "ddddddd", 3)
	h.deploy("api", "prod", "", 4.5, manifests("ccccccc"))
	h.deploy("api", "staging", "", 2, manifests("ddddddd"))
	if s := h.only(); !s.Complete || !slices.Equal(numbers(s), []string{"#4"}) || len(s.Notes) != 0 {
		t.Errorf("nothing between them is deleted: %+v", s)
	}
}
