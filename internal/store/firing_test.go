package store

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestWhatFiresAndStands(t *testing.T) {
	s := openTestStore(t)
	put := func(title string, minute int, kind model.Kind, status model.Status, env, service string) {
		t.Helper()
		if _, _, err := s.Ingest(t.Context(), testEvent(title, placesT0.Add(time.Duration(minute)*time.Minute), func(e *model.Event) {
			e.Title, e.Kind, e.Status, e.Env, e.Service = title, kind, status, env, service
		})); err != nil {
			t.Fatal(err)
		}
	}
	const ok, failed, started = model.StatusSucceeded, model.StatusFailed, model.StatusStarted
	put("api 1", 1, model.KindDeploy, ok, "prod", "api")
	put("api 2", 5, model.KindDeploy, failed, "prod", "api")
	put("api 3", 9, model.KindDeploy, ok, "prod", "api")
	put("web 1", 2, model.KindDeploy, ok, "prod", "web")
	put("remove web", 6, model.KindRemoval, ok, "prod", "web")
	put("api fires", 3, model.KindAlert, started, "prod", "api")
	put("web fires", 4, model.KindAlert, started, "prod", "web")
	put("web fires again", 8, model.KindAlert, started, "prod", "web")
	put("something fires", 4, model.KindAlert, started, "", "")
	put("old 1", 2, model.KindDeploy, ok, "old", "api")
	put("old fires", 3, model.KindAlert, started, "old", "")
	put("remove old", 4, model.KindRemoval, ok, "old", "api")
	put("old fires again", 5, model.KindAlert, started, "old", "")
	put("over", 4, model.KindAlert, ok, "prod", "api")

	titles := func(events []model.Event, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range events {
			out = append(out, e.Title)
		}
		slices.Sort(out)
		return strings.Join(slices.Compact(out), ", ")
	}
	if got, want := titles(s.Firing(t.Context())), "api fires, old fires again, something fires, web fires again"; got != want {
		t.Errorf("%s; want %s", got, want)
	}
	for minute, want := range map[int]string{0: "", 3: "api 1, old 1, web 1", 5: "api 1, api 2, web 1", 7: "api 1, api 2", 9: "api 3"} {
		if got := titles(s.Standing(t.Context(), placesT0.Add(time.Duration(minute)*time.Minute))); got != want {
			t.Errorf("after %d minutes: %q, want %q", minute, got, want)
		}
	}
}

// Without a service, only the object of a GitOps engine tells that it is the same thing.
func TestFollowsWithoutAService(t *testing.T) {
	event := func(minute int, service, object string) model.Event {
		e := *testEvent(fmt.Sprint(minute), placesT0.Add(time.Duration(minute)*time.Minute))
		e.Env, e.Service, e.Cluster, e.Namespace = "prod", service, "", ""
		if object != "" {
			e.Facts = `{"facts":{"object_kind":"HelmRelease","object_name":"` + object + `"}}`
		}
		return e
	}
	for name, tt := range map[string]struct {
		later, earlier model.Event
		want           bool
	}{
		"same object":    {event(2, "", "a"), event(1, "", "a"), true},
		"another one":    {event(2, "", "b"), event(1, "", "a"), false},
		"nobody knows":   {event(2, "", ""), event(1, "", ""), false},
		"one says":       {event(2, "", ""), event(1, "", "a"), false},
		"the other says": {event(2, "", "a"), event(1, "", ""), false},
		"with a service": {event(2, "api", "a"), event(1, "api", ""), true},
	} {
		if got := Follows(tt.later, tt.earlier); got != tt.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Somebody's word that an alert is over holds until its source says more.
func TestAlertEndedByHand(t *testing.T) {
	s := openTestStore(t)
	began := placesT0
	var told []string
	s.OnChange(func(e model.Event, transitioned bool) { told = append(told, fmt.Sprint(e.Status, " ", transitioned)) })
	live := s.Subscribe()
	defer s.Unsubscribe(live)
	deliver := func(status model.Status, lasted time.Duration, muts ...func(*model.Event)) model.Event {
		t.Helper()
		e := testEvent("am:1", began.Add(lasted), func(e *model.Event) {
			e.Kind, e.Status, e.Env, e.Title = model.KindAlert, status, "prod", "DiskFull"
			if ms := lasted.Milliseconds(); ms > 0 {
				e.DurationMS = &ms
			}
		})
		for _, m := range muts {
			m(e)
		}
		id, _, err := s.Ingest(t.Context(), e)
		if err != nil {
			t.Fatal(err)
		}
		stored, err := s.EventByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return *stored
	}
	const firing, over = model.StatusStarted, model.StatusSucceeded
	byHand := func(e *model.Event) { e.EndByHand("ana", time.Time{}) }

	id := deliver(firing, 0, func(e *model.Event) { e.Payload = `{"runbook":"disk"}` }).ID
	if e := deliver(firing, 0, byHand); e.ID != id || e.Status != over || !e.TS.Equal(began) || e.DurationMS != nil {
		t.Fatalf("ended by hand: %+v", e)
	}
	if e := deliver(firing, 0); e.ID != id || e.Status != firing || !e.TS.Equal(began) || strings.Contains(e.Payload, "ended_by_hand") {
		t.Fatalf("it still fires: %+v", e)
	}
	deliver(firing, 0, func(e *model.Event) { e.EndByHand("ana", began.Add(9*time.Hour)) })
	if e := deliver(over, 9*time.Hour, byHand); !e.TS.Equal(began.Add(9 * time.Hour)) {
		t.Fatalf("a second time by hand: %+v", e)
	}
	if e := deliver(over, 2*time.Hour); e.ID != id || !e.TS.Equal(began.Add(2*time.Hour)) || e.DurationMS == nil || *e.DurationMS != 2*3600_000 {
		t.Fatalf("its source knows better: %+v", e)
	}
	for _, status := range []model.Status{firing, over} { // delivered late
		if e := deliver(status, time.Hour); !e.TS.Equal(began.Add(2 * time.Hour)) {
			t.Fatalf("%s after the end: %+v", status, e)
		}
	}

	// The real end is no news: they know that it is over.
	if want := "started false, succeeded true, started true, succeeded true"; strings.Join(told, ", ") != want {
		t.Errorf("told %q, want %s", told, want)
	}
	n := 0
	for ; len(live) > 0; n++ {
		<-live
	}
	if n != 5 {
		t.Errorf("%d updates for live views, want 5", n)
	}
}
