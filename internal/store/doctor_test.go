package store

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// TestDoctorWebhookChurn asserts the unstable-dedup_key heuristic: many rows
// sharing (source,title,kind,status) landing in a tight window under DISTINCT
// dedup_keys are flagged, while legitimately-spaced distinct events are not.
func TestDoctorWebhookChurn(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	base := now.Add(-1 * time.Hour)
	model.RegisterSource("grafana") // mapping-webhook names are first-class sources
	model.RegisterSource("ci")

	// Churn: 6 rows, same title/kind/status, seconds apart, distinct keys —
	// the signature of a retrying sender with a timestamped dedup_key.
	for i := 0; i < 6; i++ {
		ev := testEvent(fmt.Sprintf("grafana:unstable:%d", i), base.Add(time.Duration(i)*time.Second),
			func(e *model.Event) { e.Source = "grafana"; e.Title = "DiskFull firing" })
		if _, _, err := s.Ingest(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	// Not churn: distinct titles (genuinely different changes), same window.
	for i := 0; i < 6; i++ {
		ev := testEvent(fmt.Sprintf("ci:run:%d", i), base.Add(time.Duration(i)*time.Second),
			func(e *model.Event) { e.Source = "ci"; e.Title = fmt.Sprintf("build #%d", i) })
		if _, _, err := s.Ingest(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	rep, err := s.Doctor(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	var found *WebhookChurn
	for i := range rep.WebhookChurn {
		if rep.WebhookChurn[i].Source == "grafana" {
			found = &rep.WebhookChurn[i]
		}
		if rep.WebhookChurn[i].Source == "ci" {
			t.Errorf("distinct-title source 'ci' should not be flagged as churn")
		}
	}
	if found == nil {
		t.Fatalf("expected churn flag for 'grafana', got %+v", rep.WebhookChurn)
	}
	if found.Rows < 5 || found.Title != "DiskFull firing" {
		t.Errorf("churn = %+v", *found)
	}
}

func TestDoctorWarnings(t *testing.T) { testDoctorWarnings(t, openTestStore(t)) }

// testDoctorWarnings checks that doctor only warns about events that are wrong.
func testDoctorWarnings(t *testing.T, s *Store) {
	now := time.Now().UTC()
	ingest := func(key string, ts, received time.Time, mutate func(*model.Event)) {
		t.Helper()
		ev := testEvent(key, ts, func(e *model.Event) { e.IngestedAt = received; e.Title = key }, mutate)
		if _, _, err := s.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	set := func(k model.Kind, st model.Status, env string) func(*model.Event) {
		return func(e *model.Event) { e.Kind, e.Status, e.Env = k, st, env }
	}
	hour := now.Add(-time.Hour)

	// A build, a merge and a push belong to no env. A deploy and an alert do.
	ingest("build", hour, hour, set(model.KindBuild, model.StatusSucceeded, ""))
	ingest("merge", hour, hour, set(model.KindMerge, model.StatusSucceeded, ""))
	ingest("push", hour, hour, set(model.KindPush, model.StatusSucceeded, ""))
	ingest("deploy", hour, hour, set(model.KindDeploy, model.StatusSucceeded, ""))
	ingest("alert", hour.Add(time.Minute), hour, set(model.KindAlert, model.StatusStarted, ""))
	from := func(source model.Source, cluster string) func(*model.Event) {
		return func(e *model.Event) { e.Source, e.Cluster, e.Env, e.Kind = source, cluster, "", model.KindDeploy }
	}
	ingest("from us", hour.Add(-time.Minute), hour, from(model.SourceFlux, "prod-us"))
	ingest("from us before", hour.Add(-2*time.Minute), hour, from(model.SourceFlux, "prod-us"))
	ingest("nameless", hour.Add(-3*time.Minute), hour, from(model.SourceFlux, ""))
	// Imported three hours late, and a run that took fifty minutes.
	ingest("late", now.Add(-3*time.Hour), now, set(model.KindDeploy, model.StatusSucceeded, "dev"))
	ingest("long", hour, hour, set(model.KindDeploy, model.StatusStarted, "dev"))
	ingest("long", now.Add(-10*time.Minute), now, set(model.KindDeploy, model.StatusSucceeded, "dev"))
	// A clock that is a little ahead is fine, one that is an hour ahead is not.
	ingest("close", now.Add(5*time.Minute), now, set(model.KindDeploy, model.StatusSucceeded, "dev"))
	ingest("future", now.Add(time.Hour), now, set(model.KindDeploy, model.StatusSucceeded, "dev"))
	ingest("further", now.Add(2*time.Hour), now, set(model.KindDeploy, model.StatusSucceeded, "dev"))
	ingest("flux future", now.Add(3*time.Hour), now, func(e *model.Event) { e.Source = model.SourceFlux })

	r, err := s.Doctor(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Unmapped24h != 5 || !slices.Equal(r.UnmappedSamples, []string{"alert (generic)", "from us (flux, cluster prod-us)", "nameless (flux, no cluster name)"}) {
		t.Errorf("without an env = %d %v, want the latest per sender", r.Unmapped24h, r.UnmappedSamples)
	}
	if r.ClockSkew24h != 3 {
		t.Errorf("wrong clock = %d, want only the events from the future", r.ClockSkew24h)
	}
	want := []ClockSkew{
		{Source: "flux", Count: 1, LatestTitle: "flux future", LatestTS: now.Add(3 * time.Hour).Truncate(time.Millisecond)},
		{Source: "generic", Count: 2, LatestTitle: "further", LatestTS: now.Add(2 * time.Hour).Truncate(time.Millisecond)},
	}
	if !slices.Equal(r.ClockSkewSources, want) {
		t.Errorf("wrong clocks = %+v, want %+v", r.ClockSkewSources, want)
	}
}

func TestFluxChanges(t *testing.T) { testFluxChanges(t, openTestStore(t)) }

func testFluxChanges(t *testing.T, s *Store) {
	start := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for i, e := range []struct {
		source  model.Source
		payload string
	}{
		{model.SourceFlux, `{"changes":["Deployment/shop/web configured","HelmRelease/shop/api created"]}`},
		{model.SourceFlux, `{"changes":["Kustomization/shop/api created"]}`},
		{model.SourceFlux, `{"changes":["Deployment/shop/api configured"]}`},
		{model.SourceFlux, `{"message":"HelmRelease/shop/api configured"}`},
		{model.SourceGeneric, `{"changes":["HelmRelease/shop/api created"]}`},
		{model.SourceFlux, ``},
	} {
		if _, _, err := s.Ingest(t.Context(), &model.Event{
			ID: model.NewID(), TS: start.Add(time.Duration(i) * time.Minute), IngestedAt: start, Source: e.source, Kind: model.KindReconcile,
			Status: model.StatusSucceeded, Title: strconv.Itoa(i), DedupKey: strconv.Itoa(i), Payload: e.payload,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for since, want := range map[time.Duration]string{0: "0 1", time.Second: "1", time.Hour: ""} {
		events, err := s.FluxChanges(t.Context(), start.Add(since))
		var got []string
		for _, e := range events {
			got = append(got, e.Title)
		}
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("since %s: %q, want %q, %v", since, got, want, err)
		}
	}
}
