package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

func TestOverdueEndpoint(t *testing.T) {
	srv, h := newAccessServer(t)
	get := func(path string) query.OverdueReport {
		t.Helper()
		rec := ask(h, http.MethodGet, path, readToken, "")
		var r query.OverdueReport
		if err := json.Unmarshal(rec.Body.Bytes(), &r); rec.Code != http.StatusOK || err != nil || r.Items == nil {
			t.Fatalf("%s: %d %v %s", path, rec.Code, err, rec.Body)
		}
		return r
	}
	if r := get("/api/v1/overdue"); len(r.Items) != 0 {
		t.Errorf("an empty ledger has %+v", r.Items)
	}
	ev := &model.Event{
		ID: model.NewID(), TS: time.Now().UTC().Add(-3 * time.Hour), IngestedAt: time.Now().UTC(), Source: model.SourceHelm,
		Kind: model.KindDeploy, Status: model.StatusStarted, Env: "prod", Service: "api", Title: "deploy", DedupKey: "a",
	}
	if _, _, err := srv.store.Ingest(t.Context(), ev); err != nil {
		t.Fatal(err)
	}
	if r := get("/api/v1/overdue"); len(r.Items) != 1 || r.Items[0].Check != query.CheckNotFinished {
		t.Errorf("%+v", r.Items)
	}
	if r := get("/api/v1/overdue?service=web"); len(r.Items) != 0 {
		t.Errorf("another service: %+v", r.Items)
	}
}

func TestOverdueNewsIsSentOnce(t *testing.T) {
	t0 := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	news := overdueNews{since: t0, sent: map[string]time.Time{}}
	look := func(after time.Duration, items ...query.OverdueItem) []string {
		got := []string{}
		for _, i := range news.pick(&query.OverdueReport{AsOf: t0.Add(after), Items: items}) {
			got = append(got, i.Key)
		}
		return got
	}
	old := query.OverdueItem{Key: "old", Due: t0.Add(-time.Minute)}
	a, b := query.OverdueItem{Key: "a", Due: t0.Add(time.Minute)}, query.OverdueItem{Key: "b", Due: t0.Add(time.Hour)}
	for _, step := range []struct {
		after time.Duration
		items []query.OverdueItem
		want  []string
	}{
		{5 * time.Minute, []query.OverdueItem{old, a}, []string{"a"}},
		{time.Hour, []query.OverdueItem{old, a, b}, []string{"b"}},
		{2 * time.Hour, []query.OverdueItem{b}, []string{}},
		{3 * time.Hour, []query.OverdueItem{a, b}, []string{}},
		{48 * time.Hour, []query.OverdueItem{old, a, b}, []string{}}, // listed all along
	} {
		if got := look(step.after, step.items...); !slices.Equal(got, step.want) {
			t.Errorf("after %s: %q, want %q", step.after, got, step.want)
		}
	}
}

// What holds up others can happen twice a day. Those that go on a little later than the rest
// are no news.
func TestOverdueNewsAgain(t *testing.T) {
	t0 := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	news := overdueNews{since: t0, sent: map[string]time.Time{}}
	for _, step := range []struct {
		after, since time.Duration
		want         int
	}{{time.Hour, 10 * time.Minute, 1}, {2 * time.Hour, 10 * time.Minute, 0}, {125 * time.Minute, 12 * time.Minute, 0}, {8 * time.Hour, 7 * time.Hour, 1}, {9 * time.Hour, 7 * time.Hour, 0}} {
		i := query.OverdueItem{Key: "blocked", Since: t0.Add(step.since), Due: t0.Add(step.since + 15*time.Minute)}
		if got := news.pick(&query.OverdueReport{AsOf: t0.Add(step.after), Items: []query.OverdueItem{i}}); len(got) != step.want {
			t.Errorf("after %s: %d messages, want %d", step.after, len(got), step.want)
		}
	}
}

func TestDroppedRepeatsAreASignOfLife(t *testing.T) {
	var h heard
	h.from(&model.Event{Source: model.SourceFlux, Cluster: "prod"})
	if at := h.all()[query.Stream{Source: "flux", Cluster: "prod"}]; time.Since(at) > time.Minute {
		t.Errorf("heard at %s", at)
	}
}
