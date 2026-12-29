package store

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// One removal can name everything that ran in an environment.
func TestRemovalOfSeveralPlaces(t *testing.T) {
	s := openTestStore(t)
	put := func(title string, minute int, kind model.Kind, status model.Status, at model.Place, more ...model.Place) {
		t.Helper()
		if _, _, err := s.Ingest(t.Context(), testEvent(title, placesT0.Add(time.Duration(minute)*time.Minute), func(e *model.Event) {
			e.Title, e.Kind, e.Status = title, kind, status
			e.Env, e.Cluster, e.Service, e.Places = at.Env, at.Cluster, at.Service, more
		})); err != nil {
			t.Fatal(err)
		}
	}
	const deploy, ok, failed = model.KindDeploy, model.StatusSucceeded, model.StatusFailed
	old := func(service string) model.Place { return model.Place{Env: "old", Cluster: "eks-1", Service: service} }
	put("api", 1, deploy, ok, old("api"))
	put("web", 2, deploy, ok, old("web"))
	put("web fails", 3, deploy, failed, old("web"))
	put("jobs fails", 4, deploy, failed, old("jobs"))
	put("schema fails", 5, model.KindSchemaChange, failed, old("api"))
	put("prod api", 6, deploy, ok, model.Place{Env: "prod", Cluster: "eks-1", Service: "api"})
	put("prod web", 7, deploy, ok, model.Place{Env: "prod", Cluster: "eks-2", Service: "web"})

	titles := func(events []model.Event, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range events {
			if e.Kind != model.KindRemoval {
				out = append(out, e.Title)
			}
		}
		slices.Sort(out)
		return strings.Join(slices.Compact(out), ", ")
	}
	check := func(when, runs, outcomes, standing, envs string, gone ...string) {
		t.Helper()
		if got := titles(s.LatestSucceededPerCluster(t.Context(), []string{"old", "prod"}, time.Time{}, AggScope{})); got != runs {
			t.Errorf("%s, %s runs; want %s", when, got, runs)
		}
		if got := titles(s.LatestOutcomes(t.Context())); got != outcomes {
			t.Errorf("%s, the outcomes are %s; want %s", when, got, outcomes)
		}
		if got := titles(s.Standing(t.Context(), time.Time{})); got != standing {
			t.Errorf("%s, %s stands; want %s", when, got, standing)
		}
		m, err := s.Matrix(t.Context(), nil, time.Time{}, AggScope{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(m.Envs, ", "); got != envs {
			t.Errorf("%s, the environments are %s; want %s", when, got, envs)
		}
		f, err := s.Facets(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(f.Gone)); !slices.Equal(got, gone) || !slices.Contains(f.Envs, "old") {
			t.Errorf("%s, gone are %v of %v; want %v", when, got, f.Envs, gone)
		}
	}
	check("before", "api, prod api, prod web, web", "api, jobs fails, prod api, prod web, web fails",
		"api, jobs fails, prod api, prod web, schema fails, web, web fails", "old, prod")

	put("old is gone", 10, model.KindRemoval, ok, model.Place{Env: "old", Cluster: "eks-1"}, old("api"), old("web"), old("jobs"))
	check("after", "prod api, prod web", "prod api, prod web", "prod api, prod web", "prod", "old")
	past, err := s.Matrix(t.Context(), nil, placesT0.Add(9*time.Minute), AggScope{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(past.Envs) != 2 || len(past.Services) != 2 || len(past.Services[0].Cells) != 2 {
		t.Errorf("it was there before: %+v", past)
	}
	clusters := func(want string) {
		t.Helper()
		gone, err := s.Emptied(t.Context(), "cluster", time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(slices.Sorted(maps.Keys(gone)), ", "); got != want {
			t.Errorf("clusters %q are gone, want %q", got, want)
		}
	}
	clusters("") // prod runs there

	put("overlay deleted", 11, model.KindMerge, ok, old("api"))
	check("after the clean-up in git", "prod api, prod web", "prod api, prod web", "prod api, prod web", "prod", "old")
	put("eks-1 is gone", 12, model.KindRemoval, ok, model.Place{Env: "prod", Cluster: "eks-1", Service: "api"})
	clusters("eks-1")

	put("jobs are gone", 13, model.KindRemoval, ok, old("jobs"))
	if gone, err := s.Emptied(t.Context(), "env", time.Time{}); err != nil || !gone["old"].Equal(placesT0.Add(13*time.Minute)) {
		t.Errorf("gone since %v, %v; the last removal was at 13", gone, err)
	}
	put("api is back", 20, deploy, failed, old("api"))
	check("with a new deploy", "prod web", "api is back, prod web", "api is back, prod web", "old, prod")
	clusters("")
}

func TestNothingEverEmptied(t *testing.T) {
	s := openTestStore(t)
	gone, err := s.Emptied(t.Context(), "env", time.Time{})
	if err != nil || len(gone) != 0 {
		t.Errorf("%v %v", gone, err)
	}
	// Nobody said what ran there, only that it is gone.
	if _, _, err := s.Ingest(t.Context(), testEvent("qa is gone", placesT0, func(e *model.Event) {
		e.Kind, e.Status, e.Env, e.Service = model.KindRemoval, model.StatusSucceeded, "qa", ""
	})); err != nil {
		t.Fatal(err)
	}
	gone, err = s.Emptied(t.Context(), "env", time.Time{})
	if err != nil || !gone["qa"].Equal(placesT0) {
		t.Errorf("%v %v", gone, err)
	}
}
