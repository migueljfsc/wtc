package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

// wrapStory plays what wtc wrap reports.
type wrapStory struct {
	fluxStory
	runs int
}

func newWrapStory(t *testing.T) *wrapStory { return &wrapStory{fluxStory: *newFluxStory(t, 0)} }

// attempt is one run of a command.
type attempt struct {
	after time.Duration // when it began
	took  time.Duration
	run   string
	what  string // the title after it
	exit  int
	with  map[string]any // other fields
}

func (s *wrapStory) begin(a attempt) (key string) {
	s.t.Helper()
	s.runs++
	key = fmt.Sprintf("local:%d", s.runs)
	s.report(a, key, "started", a.run, a.after, nil)
	return key
}

func (s *wrapStory) end(a attempt, key string) {
	s.t.Helper()
	status := "succeeded"
	if a.exit != 0 {
		status = "failed"
	}
	s.report(a, key, status, a.run+a.what, a.after+a.took, map[string]any{
		"duration_ms": a.took.Milliseconds(), "details": map[string]any{"exit_code": a.exit, "run": a.run},
	})
}

func (s *wrapStory) report(a attempt, key, status, title string, at time.Duration, more map[string]any) {
	s.t.Helper()
	body := map[string]any{
		"kind": "schema_change", "status": status, "env": "prod", "service": "orders", "title": title, "dedup_key": key,
		"ts": s.start.Add(at).Format(time.RFC3339),
	}
	for _, m := range []map[string]any{more, a.with} {
		for k, v := range m {
			body[k] = v
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		s.t.Error(err)
	}
	if resp, said := doRequest(s.t, http.MethodPost, s.url+"/ingest/generic", testToken, raw); resp.StatusCode >= 300 {
		s.t.Errorf("%s: %d %s", raw, resp.StatusCode, said)
	}
}

func (s *wrapStory) try(all ...attempt) {
	s.t.Helper()
	for _, a := range all {
		s.end(a, s.begin(a))
	}
}

const flyway = "flyway migrate"

func failing(after time.Duration) attempt {
	return attempt{after: after, took: 2 * time.Second, run: flyway, what: ": 42 - add index", exit: 1}
}

// Kubernetes restarts an init container until it works, at most five minutes later.
func TestRestartedMigration(t *testing.T) {
	s := newWrapStory(t)
	var counted []string
	s.st.OnChange(func(e model.Event, _ bool) { counted = append(counted, string(e.Status)) })
	s.try(failing(0))
	s.want("broken", "failed  flyway migrate: 42 - add index")
	s.try(failing(10*time.Second), failing(30*time.Second), failing(time.Minute))
	s.want("again and again", "failed  flyway migrate: 42 - add index, 4 times")

	next := failing(6 * time.Minute)
	key := s.begin(next)
	s.want("under way", "failed  flyway migrate: 42 - add index, 4 times", "started  flyway migrate")
	s.end(next, key)
	s.want("and again", "failed  flyway migrate: 42 - add index, 5 times")
	if failed := slices.DeleteFunc(slices.Clone(counted), func(s string) bool { return s != "failed" }); len(failed) != 1 {
		t.Errorf("told about %v", counted)
	}

	events, _, err := s.st.ListEvents(t.Context(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	e := events[0]
	if last := s.start.Add(next.after + next.took); !e.TS.Equal(s.start.Add(2*time.Second)) || e.Attempts().Times != 5 || !e.Attempts().Last.Equal(last) {
		t.Errorf("at %s, %+v", e.TS, e.Attempts())
	}
	if _, about := doRequest(t, http.MethodGet, s.url+"/api/v1/events/"+e.ID, testToken, nil); !strings.Contains(string(about), `"attempts":5`) {
		t.Errorf("%s", about)
	}

	works := attempt{after: 11 * time.Minute, took: time.Second, run: flyway, what: ": 42 - add index"}
	s.try(works)
	s.want("repaired", "failed  flyway migrate: 42 - add index, 5 times", "succeeded  flyway migrate: 42 - add index")
	s.try(failing(12 * time.Minute))
	s.want("broken once more", "failed  flyway migrate: 42 - add index, 5 times", "succeeded  flyway migrate: 42 - add index", "failed  flyway migrate: 42 - add index")
}

func TestOtherFailuresAreNews(t *testing.T) {
	const first, once = "failed  flyway migrate: 42 - add index", "failed  flyway migrate: 42 - add index"
	other := func(change func(*attempt)) attempt {
		a := failing(5 * time.Minute)
		change(&a)
		return a
	}
	with := func(field string, v any) attempt {
		return other(func(a *attempt) { a.with = map[string]any{field: v} })
	}
	for name, tt := range map[string]struct {
		next attempt
		want string
	}{
		"another migration": {other(func(a *attempt) { a.what = ": 43 - drop column" }), "failed  flyway migrate: 43 - drop column"},
		"another exit code": {other(func(a *attempt) { a.exit = 2 }), once},
		"much later":        {other(func(a *attempt) { a.after = 16 * time.Minute }), once},
		"another env":       {with("env", "staging"), once},
		"no env":            {with("env", ""), once},
		"another service":   {with("service", "cart"), once},
		"no service":        {with("service", ""), once},
		"another cluster":   {with("cluster", "eu"), once},
		"another namespace": {with("namespace", "eu"), once},
		"another source":    {with("source", "manual"), once},
		"a deploy":          {with("kind", "deploy"), once},
		"with its own key":  {with("dedup_key", "orders:42"), once},
	} {
		t.Run(name, func(t *testing.T) {
			s := newWrapStory(t)
			s.try(failing(0), tt.next)
			s.want(name, first, tt.want)
		})
	}

	t.Run("deploys", func(t *testing.T) {
		s := newWrapStory(t)
		a, b := failing(0), failing(time.Minute)
		a.with = map[string]any{"kind": "deploy"}
		b.with = a.with
		s.try(a, b)
		s.want("two of them", first, once)
	})
}

func TestRetriesInBetween(t *testing.T) {
	s := newWrapStory(t)
	seeds := func(after time.Duration) attempt {
		return attempt{after: after, took: time.Second, run: "./seed.sh", with: map[string]any{"kind": "schema_change"}}
	}
	s.try(failing(0), seeds(time.Minute), failing(2*time.Minute))
	s.want("another command", "failed  flyway migrate: 42 - add index, 2 times", "succeeded  ./seed.sh")

	nothing := attempt{after: 3 * time.Minute, took: time.Second, run: flyway, what: ": nothing to do", with: map[string]any{"kind": "reconcile"}}
	s.try(nothing, failing(4*time.Minute))
	s.want("it was fine", "failed  flyway migrate: 42 - add index, 2 times", "succeeded  ./seed.sh", "failed  flyway migrate: 42 - add index")

	s = newWrapStory(t)
	slow := failing(0)
	slow.took = time.Hour
	again := failing(time.Hour + time.Minute)
	again.took = 50 * time.Minute
	s.try(slow, again)
	s.want("a long one", "failed  flyway migrate: 42 - add index, 2 times")

	s = newWrapStory(t)
	for i := range 20 {
		s.try(failing(time.Duration(i) * 5 * time.Minute))
	}
	s.want("for hours", "failed  flyway migrate: 42 - add index, 20 times")
}

// Several replicas start at the same time.
func TestRetriesAtOnce(t *testing.T) {
	s := newWrapStory(t)
	var all sync.WaitGroup
	for i := range 6 {
		a, key := failing(0), fmt.Sprintf("local:r%d", i)
		all.Go(func() {
			s.report(a, key, "started", a.run, 0, nil)
			s.end(a, key)
		})
	}
	all.Wait()
	s.want("six of them", "failed  flyway migrate: 42 - add index, 6 times")
}

// What ran before wtc heard of it is no deploy, however useful it is to know.
func TestWhatRanBeforeCountsNowhere(t *testing.T) {
	s := newFluxStory(t, 0)
	var told []string
	s.st.OnChange(func(e model.Event, _ bool) { told = append(told, e.Title) })
	s.post(say{0, kust, "a", fine, finished})
	alert := `{"kind":"alert","status":"failed","env":"dev","service":"api","title":"HighErrorRate","ts":"` + s.start.Add(5*time.Minute).Format(time.RFC3339) + `"}`
	if resp, body := doRequest(t, http.MethodPost, s.url+"/ingest/generic", testToken, []byte(alert)); resp.StatusCode >= 300 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if len(told) != 1 || told[0] != "HighErrorRate" {
		t.Errorf("told about %q", told)
	}
	since := "since=" + s.start.Add(-time.Hour).UTC().Format(time.RFC3339)
	get := func(path string, v any) {
		t.Helper()
		resp, body := doRequest(t, http.MethodGet, s.url+"/api/v1/"+path, testToken, nil)
		if err := json.Unmarshal(body, v); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
		}
	}
	var dora query.DORAReport
	if get("dora?"+since, &dora); dora.Overall.Deploys != 0 || dora.Overall.Unchanged != 1 || dora.Overall.Failures != 0 {
		t.Errorf("DORA: %+v", dora.Overall)
	}
	var stats store.DeployStats
	if get("stats/deploys?"+since, &stats); len(stats.Envs) != 0 {
		t.Errorf("stats: %+v", stats.Envs)
	}
	var handoff query.HandoffReport
	if get("handoff?"+since, &handoff); len(handoff.DeploysByEnv) != 0 {
		t.Errorf("handoff: %+v", handoff.DeploysByEnv)
	}
	var blast query.BlastReport
	if get("blast?env=dev&ts="+s.start.Add(5*time.Minute).UTC().Format(time.RFC3339), &blast); len(blast.Suspects) != 0 {
		t.Errorf("blamed: %+v", blast.Suspects)
	}

	s.post(say{10 * time.Minute, kust, "b", "Progressing", changedApi}, say{11 * time.Minute, kust, "b", fine, finished})
	if get("dora?"+since, &dora); dora.Overall.Deploys != 1 || dora.Overall.Unchanged != 1 {
		t.Errorf("DORA with a deploy: %+v", dora.Overall)
	}
	if get("stats/deploys?"+since, &stats); len(stats.Envs) != 1 || stats.Envs[0].Total != 1 {
		t.Errorf("stats with a deploy: %+v", stats.Envs)
	}
	if get("handoff?"+since, &handoff); handoff.DeploysByEnv["dev"].Total != 1 {
		t.Errorf("handoff with a deploy: %+v", handoff.DeploysByEnv)
	}
}
