package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestRelabel(t *testing.T)   { testRelabel(t, openTestStore(t)) }
func TestPGRelabel(t *testing.T) { testRelabel(t, openTestPG(t)) }

func testRelabel(t *testing.T, st *Store) {
	t.Helper()
	told := 0
	st.SetNotifyFunc(func(model.Event, bool) { told++ })
	const total = 2*relabelPage + 3
	for i := range total {
		ev := testEvent(fmt.Sprintf("r:%d", i), placesT0.Add(time.Duration(i)*time.Second), func(e *model.Event) {
			e.Service, e.Env, e.Owner, e.Title = "old-name", "dev", "", fmt.Sprintf("event %d", i)
			e.Facts, e.Payload = fmt.Sprintf(`{"n":%d}`, i), `{"a":1}`
			if i == 0 {
				e.Facts = ""
			}
		})
		if _, _, err := st.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	told = 0

	seen := map[string]int{}
	rename := func(e model.Event) (model.Event, bool, error) {
		seen[e.DedupKey]++
		if e.DedupKey == "r:1" || e.Service == "shop" {
			return e, false, nil
		}
		if e.DedupKey == "r:2" {
			return e, false, errors.New("damaged")
		}
		e.Service, e.Env, e.Cluster, e.Namespace, e.Actor, e.Owner = "shop", "", "eu", "apps", "ann", "team"
		e.Kind, e.Payload, e.Facts = model.KindMerge, `{"a":2}`, `{"n":"new"}`
		e.Places = []model.Place{{Env: "dev", Service: "shop"}, {Env: "prod", Service: "shop"}}
		e.Title, e.Ref, e.Status = "not a label", "not a label", model.StatusFailed
		return e, true, nil
	}

	// A look changes nothing.
	run, err := st.Relabel(t.Context(), false, rename)
	if err != nil || run.Checked != total-1 || run.Changed != total-3 || run.Failed != 1 {
		t.Fatalf("%+v, %v", run, err)
	}
	if got, _, _ := st.ListEvents(t.Context(), Filter{Services: []string{"shop"}}); len(got) != 0 {
		t.Fatalf("written: %+v", got)
	}

	clear(seen)
	if run, err = st.Relabel(t.Context(), true, rename); err != nil || run.Checked != total-1 || run.Changed != total-3 {
		t.Fatalf("%+v, %v", run, err)
	}
	for key, n := range seen {
		if n != 1 {
			t.Errorf("%s was looked at %d times", key, n)
		}
	}
	if seen["r:0"] != 0 {
		t.Error("an event without facts has nothing to go by")
	}
	list := func(f Filter) []model.Event {
		t.Helper()
		f.Limit = maxLimit
		events, _, err := st.ListEvents(t.Context(), f)
		if err != nil {
			t.Fatal(err)
		}
		return events
	}
	if got := list(Filter{Services: []string{"old-name"}}); len(got) != 3 {
		t.Errorf("%d events kept their name, want 3", len(got))
	}
	e := list(Filter{Envs: []string{"prod"}, Query: "shop"})[0] // both the places and the search know
	if e.Service != "shop" || e.Env != "" || e.Cluster != "eu" || e.Namespace != "apps" || e.Actor != "ann" || e.Owner != "team" ||
		e.Kind != model.KindMerge || e.Payload != `{"a":2}` || e.Facts != `{"n":"new"}` || len(e.Places) != 2 {
		t.Errorf("not stored: %+v", e)
	}
	if !strings.HasPrefix(e.Title, "event ") || e.Ref == "not a label" || e.Status == model.StatusFailed {
		t.Errorf("more than labels: %+v", e)
	}
	if run, err = st.Relabel(t.Context(), true, rename); err != nil || run.Changed != 0 {
		t.Errorf("again: %+v, %v", run, err)
	}
	if told != 0 {
		t.Errorf("%d notifications", told)
	}
}

// What is known now, for people to look at before and after.
func TestRelabelSaysWhatChanges(t *testing.T) {
	st := openTestStore(t)
	for i, service := range []string{"a", "b", "b"} {
		if _, _, err := st.Ingest(t.Context(), testEvent(fmt.Sprintf("s:%d", i), placesT0, func(e *model.Event) {
			e.Service, e.Env, e.Facts, e.Title = service, "dev", "{}", fmt.Sprintf("event %d", i)
		})); err != nil {
			t.Fatal(err)
		}
	}
	run, err := st.Relabel(t.Context(), false, func(e model.Event) (model.Event, bool, error) {
		e.Service = "shop"
		if e.Title == "event 0" {
			e.Env, e.Payload = "", `{"image_bumps":[]}`
			e.Places = []model.Place{{Env: "staging", Service: "shop"}, {Env: "prod", Service: "shop"}}
		}
		return e, true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range run.Changes {
		got = append(got, fmt.Sprintf("%s %q>%q %d %s", c.Field, c.From, c.To, c.Events, c.Example.Title))
	}
	want := []string{`service "b">"shop" 2 event 1`, `env "dev">"staging, prod" 1 event 0`, `images "">"" 1 event 0`, `service "a">"shop" 1 event 0`}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// Events keep arriving meanwhile.
func TestRelabelLeavesOutWhatChangedMeanwhile(t *testing.T) {
	st := openTestStore(t)
	put := func(status model.Status, service, facts string) {
		t.Helper()
		if _, _, err := st.Ingest(t.Context(), testEvent("m:1", placesT0, func(e *model.Event) {
			e.Status, e.Service, e.Facts = status, service, facts
		})); err != nil {
			t.Fatal(err)
		}
	}
	put(model.StatusStarted, "old", `{"n":1}`)
	run, err := st.Relabel(t.Context(), true, func(e model.Event) (model.Event, bool, error) {
		put(model.StatusSucceeded, "newer", `{"n":2}`)
		e.Service = "shop"
		return e, true, nil
	})
	if err != nil || run.Changed != 0 {
		t.Fatalf("%+v, %v", run, err)
	}
	if got, _, _ := st.ListEvents(t.Context(), Filter{}); len(got) != 1 || got[0].Service != "newer" {
		t.Errorf("%+v", got)
	}
}
