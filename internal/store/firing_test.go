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
