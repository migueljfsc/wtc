package query

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func doraStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "wtc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func ingestEv(t *testing.T, st *store.Store, ev *model.Event) {
	t.Helper()
	ev.ID = model.NewID()
	if ev.IngestedAt.IsZero() {
		ev.IngestedAt = ev.TS
	}
	if ev.Status == "" {
		ev.Status = model.StatusSucceeded
	}
	if ev.Title == "" {
		ev.Title = ev.DedupKey
	}
	if _, _, err := st.Ingest(context.Background(), ev); err != nil {
		t.Fatalf("ingest %s: %v", ev.DedupKey, err)
	}
}

func doraGroup(groups []DORAGroup, key string) *DORAGroup {
	for i := range groups {
		if groups[i].Key == key {
			return &groups[i]
		}
	}
	return nil
}

func TestDORA(t *testing.T) {
	st := doraStore(t)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ms := func(v int64) *int64 { return &v }
	dep := model.SourceGeneric

	// prod (owner platform): 3 deploys — one failed, one clean-then-alerted,
	// one clean. staging (owner data): 1 clean deploy.
	ingestEv(t, st, &model.Event{DedupKey: "d1", Source: dep, Kind: model.KindDeploy, Env: "prod", Owner: "platform", Service: "api", TS: base})
	ingestEv(t, st, &model.Event{DedupKey: "d2", Source: dep, Kind: model.KindDeploy, Env: "prod", Owner: "platform", Service: "api", TS: base.Add(time.Hour), Status: model.StatusFailed})
	ingestEv(t, st, &model.Event{DedupKey: "d3", Source: dep, Kind: model.KindDeploy, Env: "prod", Owner: "platform", Service: "api", TS: base.Add(2 * time.Hour)})
	ingestEv(t, st, &model.Event{DedupKey: "s1", Source: dep, Kind: model.KindDeploy, Env: "staging", Owner: "data", Service: "worker", TS: base.Add(3 * time.Hour)})

	// An alert that began 10m after d3 in prod and lasted 30m (its ts is when it
	// ended) → makes d3 a failure; 30-min MTTR.
	ingestEv(t, st, &model.Event{DedupKey: "a1", Source: model.SourceAlertmanager, Kind: model.KindAlert, Env: "prod", Owner: "platform", TS: base.Add(2*time.Hour + 40*time.Minute), DurationMS: ms(30 * 60 * 1000)})

	r, err := DORA(context.Background(), st, resolver(t), base.Add(-time.Hour), base.Add(4*time.Hour), time.Hour, store.AggScope{})
	if err != nil {
		t.Fatal(err)
	}

	// prod: 3 deploys, 2 failures (d2 failed outright, d3 alert-followed) → CFR 2/3.
	prod := doraGroup(r.ByEnv, "prod")
	if prod == nil || prod.Deploys != 3 || prod.Failures != 2 {
		t.Fatalf("prod = %+v, want 3 deploys / 2 failures", prod)
	}
	if prod.ChangeFailureRate < 0.66 || prod.ChangeFailureRate > 0.67 {
		t.Errorf("prod CFR = %v, want ~0.667", prod.ChangeFailureRate)
	}
	if prod.MTTRSeconds == nil || *prod.MTTRSeconds != 1800 {
		t.Errorf("prod MTTR = %v, want 1800s", prod.MTTRSeconds)
	}

	// staging: 1 clean deploy, no failures, no incidents.
	stg := doraGroup(r.ByEnv, "staging")
	if stg == nil || stg.Deploys != 1 || stg.Failures != 0 || stg.MTTRSeconds != nil {
		t.Errorf("staging = %+v, want 1 deploy / 0 failures / no MTTR", stg)
	}

	// owner grouping mirrors env here.
	if plat := doraGroup(r.ByOwner, "platform"); plat == nil || plat.Failures != 2 {
		t.Errorf("owner platform = %+v, want 2 failures", plat)
	}

	// overall: 4 deploys, 2 failures.
	if r.Overall.Deploys != 4 || r.Overall.Failures != 2 {
		t.Errorf("overall = %+v, want 4 deploys / 2 failures", r.Overall)
	}
	if r.WindowSeconds != 3600 {
		t.Errorf("window = %d, want 3600", r.WindowSeconds)
	}
}

// A deploy just outside the failure window is not attributed the later alert.
func TestDORAWindowBoundary(t *testing.T) {
	st := doraStore(t)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	ingestEv(t, st, &model.Event{DedupKey: "d", Source: model.SourceGeneric, Kind: model.KindDeploy, Env: "prod", TS: base})
	// Alert 90 min later — outside a 60-min window.
	ingestEv(t, st, &model.Event{DedupKey: "a", Source: model.SourceAlertmanager, Kind: model.KindAlert, Env: "prod", TS: base.Add(90 * time.Minute)})

	r, err := DORA(context.Background(), st, resolver(t), base.Add(-time.Hour), base.Add(3*time.Hour), time.Hour, store.AggScope{})
	if err != nil {
		t.Fatal(err)
	}
	if prod := doraGroup(r.ByEnv, "prod"); prod == nil || prod.Failures != 0 {
		t.Errorf("prod = %+v, want 0 failures (alert outside window)", prod)
	}
}

// A resolved alert's ts is when it ended; what makes a deploy a failure is an
// alert that began after it.
func TestDORACountsAlertsFromWhenTheyBegan(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name          string
		began         time.Duration // relative to the deploy
		lasted        time.Duration
		until         time.Duration
		wantFailures  int
		wantIncidents int
	}{
		{"already firing before the deploy", -20 * time.Minute, 30 * time.Minute, 12 * time.Hour, 0, 1},
		{"outlasts the attribution window", 10 * time.Minute, 5 * time.Hour, 12 * time.Hour, 1, 1},
		{"resolves after the period ends", 10 * time.Minute, 5 * time.Hour, 2 * time.Hour, 1, 0},
		{"begins after the period ends", 40 * time.Minute, time.Hour, 30 * time.Minute, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := doraStore(t)
			ms := tc.lasted.Milliseconds()
			ingestEv(t, st, &model.Event{DedupKey: "d", Source: model.SourceGeneric, Kind: model.KindDeploy, Env: "prod", TS: base})
			ingestEv(t, st, &model.Event{DedupKey: "a", Source: model.SourceAlertmanager, Kind: model.KindAlert, Env: "prod", TS: base.Add(tc.began + tc.lasted), DurationMS: &ms})

			r, err := DORA(context.Background(), st, resolver(t), base.Add(-time.Hour), base.Add(tc.until), time.Hour, store.AggScope{})
			if err != nil {
				t.Fatal(err)
			}
			if r.Overall.Failures != tc.wantFailures || r.Overall.Incidents != tc.wantIncidents {
				t.Errorf("failures = %d, incidents = %d; want %d and %d",
					r.Overall.Failures, r.Overall.Incidents, tc.wantFailures, tc.wantIncidents)
			}
		})
	}
}

// Flux reports a commit as applied again after it recovered. That is no deployment;
// going back to an older commit is.
func TestDORACountsNoRecoveries(t *testing.T) {
	st := doraStore(t)
	for i, d := range []struct {
		ref    string
		status model.Status
		source model.Source
	}{
		{"aaa1111", model.StatusSucceeded, model.SourceFlux},
		{"aaa1111", model.StatusFailed, model.SourceFlux},
		{"aaa1111", model.StatusSucceeded, model.SourceFlux}, // recovered
		{"bbb2222", model.StatusFailed, model.SourceFlux},
		{"bbb2222", model.StatusSucceeded, model.SourceFlux}, // slow, but it is the first time
		{"aaa1111", model.StatusSucceeded, model.SourceFlux}, // rolled back
		{"ccc3333", model.StatusSucceeded, model.SourceHelm},
		{"ccc3333", model.StatusSucceeded, model.SourceHelm}, // somebody ran it again
	} {
		ingestEv(t, st, &model.Event{
			DedupKey: fmt.Sprint(i), Title: "deploy", Source: d.source, Kind: model.KindDeploy, Status: d.status,
			Env: "prod", Service: string(d.source), Ref: d.ref, TS: t0.Add(time.Duration(i) * time.Minute),
		})
	}
	r, err := DORA(t.Context(), st, resolver(t), t0, t0.Add(time.Hour), 0, store.AggScope{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Overall.Deploys != 7 {
		t.Errorf("%d deployments, want 7", r.Overall.Deploys)
	}
}
