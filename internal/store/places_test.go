package store

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestPlaces(t *testing.T)     { testPlaces(t, openTestStore(t)) }
func TestPGPlaces(t *testing.T)   { testPlaces(t, openTestPG(t)) }
func TestPlacesKept(t *testing.T) { testPlacesKept(t, openTestStore(t)) }
func TestPGPlacesKept(t *testing.T) {
	testPlacesKept(t, openTestPG(t))
}

var placesT0 = time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)

func testPlaces(t *testing.T, st *Store) {
	t.Helper()
	put := func(key string, minute int, mut func(*model.Event)) {
		t.Helper()
		ev := testEvent(key, placesT0.Add(time.Duration(minute)*time.Minute), mut)
		ev.Title = key
		if _, _, err := st.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	in := func(env, service string) func(*model.Event) {
		return func(e *model.Event) { e.Env, e.Service, e.Status = env, service, model.StatusSucceeded }
	}
	put("prod-1", 1, in("prod", "api"))
	put("both", 2, func(e *model.Event) {
		in("staging", "api")(e)
		e.Kind, e.Cluster, e.Owner, e.Repo = model.KindMerge, "eu-staging", "payments", "acme/shop"
		e.Places = []model.Place{
			{Env: "staging", Cluster: "eu-staging", Service: "api", Owner: "payments"},
			{Env: "prod", Cluster: "eu-prod", Service: "web", Owner: "shop"},
		}
	})
	put("staging-1", 3, in("staging", "api"))
	put("prod-2", 4, in("prod", "api"))
	put("dev-1", 5, in("dev", "web"))

	list := func(f Filter) string {
		t.Helper()
		var got []string
		for {
			events, next, err := st.ListEvents(t.Context(), f)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range events {
				got = append(got, e.Title)
			}
			if f.Cursor = next; next == "" {
				return strings.Join(got, " ")
			}
		}
	}
	for _, tt := range []struct {
		name string
		f    Filter
		want string
	}{
		{"its own environment", Filter{Envs: []string{"staging"}}, "staging-1 both"},
		{"the other one, in order", Filter{Envs: []string{"prod"}}, "prod-2 both prod-1"},
		{"page by page", Filter{Envs: []string{"prod"}, Limit: 1}, "prod-2 both prod-1"},
		{"both, once", Filter{Envs: []string{"staging", "prod"}}, "prod-2 staging-1 both prod-1"},
		{"the other service", Filter{Services: []string{"web"}}, "dev-1 both"},
		{"the other cluster", Filter{Clusters: []string{"eu-prod"}}, "both"},
		{"the other owner", Filter{Owners: []string{"shop"}}, "both"},
		{"one place has it all", Filter{Envs: []string{"prod"}, Services: []string{"web"}}, "both"},
		{"no place has both", Filter{Envs: []string{"prod"}, Services: []string{"api"}}, "prod-2 prod-1"},
		{"other filters count", Filter{Envs: []string{"prod"}, Kinds: []string{"merge"}}, "both"},
		{"and leave it out", Filter{Envs: []string{"prod"}, Kinds: []string{"manual"}}, "prod-2 prod-1"},
		{"the time counts", Filter{Envs: []string{"prod"}, Since: placesT0.Add(3 * time.Minute)}, "prod-2"},
		{"the search counts", Filter{Envs: []string{"prod"}, Query: "both"}, "both"},
		{"searched for", Filter{Query: "eu-prod"}, "both"},
		{"field names aren't text", Filter{Query: "cluster"}, ""},
		{"nowhere", Filter{Envs: []string{"qa"}}, ""},
	} {
		if got := list(tt.f); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}

	// The dashboard's chart counts what the list shows.
	for env, want := range map[string]int{"prod": 3, "staging": 2, "dev": 1, "qa": 0} {
		stats, err := st.ActivityStats(t.Context(), placesT0, placesT0.Add(time.Hour), "day", AggScope{Envs: []string{env}})
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, b := range stats.Buckets {
			total += b.Total
		}
		if total != want {
			t.Errorf("%s: %d events counted, want %d", env, total, want)
		}
	}

	facets, err := st.Facets(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(facets.Clusters, "eu-prod") || !slices.Contains(facets.Owners, "shop") ||
		!slices.Contains(facets.Links, FacetLink{Service: "web", Repo: "acme/shop", Owner: "shop"}) {
		t.Errorf("not offered as filters: %+v", facets)
	}
}

func testPlacesKept(t *testing.T, st *Store) {
	t.Helper()
	var heard []model.Event
	st.SetNotifyFunc(func(e model.Event, _ bool) { heard = append(heard, e) })
	both := []model.Place{{Env: "staging", Service: "api"}, {Env: "prod", Service: "api"}}
	put := func(status model.Status, mut func(*model.Event)) *model.Event {
		t.Helper()
		ev := testEvent("places:1", placesT0, func(e *model.Event) { e.Kind, e.Status, e.Env = model.KindMerge, status, "" })
		mut(ev)
		id, _, err := st.Ingest(t.Context(), ev)
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.EventByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	nothing := func(*model.Event) {}
	known := func(e *model.Event) { e.Env, e.Places = "staging", both }

	if e := put(model.StatusStarted, nothing); e.Places != nil {
		t.Errorf("places from nowhere: %+v", e.Places)
	}
	// The poller knows the files, even of a change that sets no image tag.
	if e := put(model.StatusStarted, known); !slices.Equal(e.Places, both) || e.Env != "staging" {
		t.Errorf("not filled in: %q %+v", e.Env, e.Places)
	}
	if e := put(model.StatusSucceeded, nothing); !slices.Equal(e.Places, both) {
		t.Errorf("lost with a new status: %+v", e.Places)
	}
	// A change to one environment has no places, but the poller knows which one it is.
	alone := func(env string) *model.Event {
		return testEvent("places:2", placesT0, func(e *model.Event) { e.Kind, e.Env, e.Facts = model.KindMerge, env, `{"env":"`+env+`"}` })
	}
	for _, env := range []string{"", "prod", "staging"} {
		if _, _, err := st.Ingest(t.Context(), alone(env)); err != nil {
			t.Fatal(err)
		}
	}
	if got, _, err := st.ListEvents(t.Context(), Filter{Envs: []string{"prod"}, Kinds: []string{"merge"}, Limit: 1}); err != nil ||
		len(got) != 1 || got[0].DedupKey != "places:2" || got[0].Facts != `{"env":"prod"}` {
		t.Errorf("%v: environment not filled in, or more than once: %+v", err, got)
	}
	if n := len(heard); n != 3 || !slices.Equal(heard[1].Places, both) {
		t.Errorf("told %d times, last about %+v", n, heard[n-1].Places)
	}
}
