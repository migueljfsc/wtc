package store

import (
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestReleases(t *testing.T)   { testReleases(t, openTestStore(t)) }
func TestPGReleases(t *testing.T) { testReleases(t, openTestPG(t)) }

func testReleases(t *testing.T, s *Store) {
	ctx := t.Context()
	at := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
	api := model.Release{
		Cluster: "prod", Namespace: "apps", Name: "api", Kustomization: "flux-system/apps",
		Applied: "a", Values: "b", AppliedAt: at, Waiting: 2, Chart: "e", Last: "c", Running: "d",
		Early: "id-1", EarlyAt: at.Add(time.Second), EarlyFailed: true,
	}

	if r, err := s.Release(ctx, "prod", "apps", "api"); err != nil || r != (model.Release{Cluster: "prod", Namespace: "apps", Name: "api"}) {
		t.Fatalf("unknown release: %+v, %v", r, err)
	}
	other := model.Release{Cluster: "prod", Namespace: "apps", Name: "web", Kustomization: "flux-system/other"}
	staging := model.Release{Cluster: "staging", Namespace: "apps", Name: "api", Kustomization: "flux-system/apps"}
	for _, r := range []model.Release{{Cluster: "prod", Namespace: "apps", Name: "api"}, other, staging, api} { // api a second time
		if err := s.SaveRelease(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if r, err := s.Release(ctx, "prod", "apps", "api"); err != nil || r != api {
		t.Errorf("got %+v, %v, want %+v", r, err, api)
	}
	if rs, err := s.ReleasesOf(ctx, "prod", "flux-system/apps"); err != nil || len(rs) != 1 || rs[0] != api {
		t.Errorf("of the Kustomization: %+v, %v", rs, err)
	}
	if err := s.DeleteRelease(ctx, "prod", "apps", "api"); err != nil {
		t.Fatal(err)
	}
	if rs, err := s.ReleasesOf(ctx, "prod", "flux-system/apps"); err != nil || len(rs) != 0 {
		t.Errorf("after deleting: %+v, %v", rs, err)
	}
}

func TestSetRef(t *testing.T)   { testSetRef(t, openTestStore(t)) }
func TestPGSetRef(t *testing.T) { testSetRef(t, openTestPG(t)) }

// An open page has to hear of the commit, too.
func testSetRef(t *testing.T, s *Store) {
	id, _, err := s.Ingest(t.Context(), testEvent("flux:x", time.Now(), func(e *model.Event) { e.Ref = "old" }))
	if err != nil {
		t.Fatal(err)
	}
	heard := s.Subscribe()
	defer s.Unsubscribe(heard)
	if err := s.SetRef(t.Context(), id, "new"); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-heard:
		if e.ID != id || e.Ref != "new" || e.Payload != "" {
			t.Errorf("heard %+v", e)
		}
	case <-time.After(time.Second):
		t.Error("nobody was told")
	}
	if e, err := s.EventByID(t.Context(), id); err != nil || e.Ref != "new" {
		t.Errorf("%+v, %v", e, err)
	}
	if err := s.SetRef(t.Context(), "gone", "new"); err != nil { // retention may have taken it
		t.Error(err)
	}
}

func TestAmend(t *testing.T)   { testAmend(t, openTestStore(t)) }
func TestPGAmend(t *testing.T) { testAmend(t, openTestPG(t)) }

func testAmend(t *testing.T, s *Store) {
	id, _, err := s.Ingest(t.Context(), testEvent("flux:x", time.Now(), func(e *model.Event) { e.Kind, e.Title = model.KindReconcile, "nothing changed" }))
	if err != nil {
		t.Fatal(err)
	}
	if seen, _, err := s.ListEvents(t.Context(), Filter{}); err != nil || len(seen) != 0 {
		t.Errorf("a reconcile is listed without asking: %+v, %v", seen, err)
	}
	if seen, err := s.EventsInWindow(t.Context(), time.Time{}, time.Time{}, nil); err != nil || len(seen) != 0 {
		t.Errorf("or counted: %+v, %v", seen, err)
	}
	var notified []model.Event
	s.SetNotifyFunc(func(e model.Event, _ bool) { notified = append(notified, e) })
	heard := s.Subscribe()
	defer s.Unsubscribe(heard)
	if _, _, err := s.Ingest(t.Context(), testEvent("flux:y", time.Now(), func(e *model.Event) { e.Kind = model.KindReconcile })); err != nil || len(heard)+len(notified) > 0 {
		t.Errorf("told about nothing: %d, %+v, %v", len(heard), notified, err)
	}
	if err := s.Amend(t.Context(), &model.Event{ID: id, Kind: model.KindDeploy, Title: "Deployment api configured", Payload: `{"changes":[]}`}); err != nil {
		t.Fatal(err)
	}
	if e := <-heard; e.ID != id || e.Kind != model.KindDeploy {
		t.Errorf("heard %+v", e)
	}
	if err := s.Amend(t.Context(), &model.Event{ID: id, Kind: model.KindDeploy, Title: "Deployment api configured", Payload: `{"changes":[]}`}); err != nil || len(notified) != 1 || notified[0].ID != id {
		t.Errorf("a deploy after all is news once: %+v, %v", notified, err)
	}
	found, _, err := s.ListEvents(t.Context(), Filter{Query: "configured"})
	if err != nil || len(found) != 1 || found[0].Payload != `{"changes":[]}` {
		t.Errorf("%+v, %v", found, err)
	}
}

func TestEventsByCommit(t *testing.T)   { testEventsByCommit(t, openTestStore(t)) }
func TestPGEventsByCommit(t *testing.T) { testEventsByCommit(t, openTestPG(t)) }

// Commits are stored as the source writes them: Flux shortens those of charts.
func testEventsByCommit(t *testing.T, s *Store) {
	full := "448665d2d977540d702fe68d4cf27076e891c6fc"
	for _, ref := range []string{full, full[:12], full[:7], full[:6], "448665d2d978", "main", ""} {
		ev := testEvent("deploy:"+ref, placesT0, func(e *model.Event) { e.Kind, e.Ref = model.KindDeploy, ref })
		if _, _, err := s.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	for asked, want := range map[string][]string{
		full:      {full, full[:12], full[:7]},
		full[:12]: {full, full[:12], full[:7]},
		full[:7]:  {full, full[:12], full[:7], "448665d2d978"},
	} {
		events, err := s.EventsByRefPrefix(t.Context(), asked, []model.Kind{model.KindDeploy})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range events {
			got = append(got, e.Ref)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", asked, got, want)
		}
	}
}
