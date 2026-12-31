package store

import (
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestReleases(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
	api := model.Release{
		Cluster: "prod", Namespace: "apps", Name: "api", Kustomization: "flux-system/apps",
		Applied: "a", Values: "b", AppliedAt: at, Prior: "f", PriorAt: at.Add(-time.Minute), Waiting: 2, Chart: "e", Last: "c", Running: "d",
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

func TestRecentByKey(t *testing.T) {
	s := openTestStore(t)
	at := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
	for i, key := range []string{"flux:shop/api:a", "flux:shop/api:b", "flux:shop/api:c", "flux:shop/api-cache:a", "flux:shop/api:late"} {
		if _, _, err := s.Ingest(t.Context(), testEvent(key, at.Add(time.Duration(i)*time.Minute))); err != nil {
			t.Fatal(err)
		}
	}
	found, err := s.RecentByKey(t.Context(), "flux:shop/api:", at.Add(3*time.Minute), 2)
	if err != nil || len(found) != 2 || found[0].DedupKey != "flux:shop/api:c" || found[1].DedupKey != "flux:shop/api:b" {
		t.Errorf("%+v, %v", found, err)
	}
}

func TestLatestDeployByKey(t *testing.T) {
	s := openTestStore(t)
	at := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
	for i, e := range []struct {
		key    string
		kind   model.Kind
		status model.Status
	}{
		{"flux:shop/api:a", model.KindDeploy, model.StatusSucceeded},
		{"flux:shop/api:b", model.KindRollback, model.StatusSucceeded},
		{"flux:shop/api:c", model.KindDeploy, model.StatusFailed},
		{"flux:shop/api:d", model.KindReconcile, model.StatusSucceeded},
		{"flux:shop/api-cache:a", model.KindDeploy, model.StatusSucceeded},
		{"flux:shop/api:late", model.KindDeploy, model.StatusSucceeded},
	} {
		ev := testEvent(e.key, at.Add(time.Duration(i)*time.Minute))
		ev.Kind, ev.Status = e.kind, e.status
		if _, _, err := s.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	for until, want := range map[time.Duration]string{4 * time.Minute: "flux:shop/api:b", 0: "flux:shop/api:a", time.Hour: "flux:shop/api:late", -time.Minute: ""} {
		e, err := s.LatestDeployByKey(t.Context(), "flux:shop/api:", at.Add(until))
		if err != nil {
			t.Fatal(err)
		}
		if e == nil {
			e = &model.Event{}
		}
		if e.DedupKey != want {
			t.Errorf("after %s: %q, want %q", until, e.DedupKey, want)
		}
	}
}

func TestRetriedSince(t *testing.T) {
	s := openTestStore(t)
	since := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
	for key, e := range map[string]struct {
		began, last time.Duration
		status      model.Status
	}{
		"goes on":          {-time.Hour, time.Minute, model.StatusFailed},
		"longer":           {-2 * time.Hour, time.Second, model.StatusFailed},
		"stopped":          {-time.Hour, -time.Minute, model.StatusFailed},
		"began afterwards": {time.Minute, time.Hour, model.StatusFailed},
		"a rollback":       {-time.Hour, time.Minute, model.StatusSucceeded},
		"tried once":       {-time.Hour, 0, model.StatusFailed},
	} {
		if _, _, err := s.Ingest(t.Context(), testEvent(key, since.Add(e.began), func(ev *model.Event) {
			ev.Kind, ev.Status, ev.Payload = model.KindDeploy, e.status, `{"message":"x"}`
			if e.last != 0 {
				ev.Payload = `{"attempts":2,"last_attempt":"` + since.Add(e.last).Format(time.RFC3339) + `"}`
			}
		})); err != nil {
			t.Fatal(err)
		}
	}
	found, err := s.RetriedSince(t.Context(), since)
	if err != nil || len(found) != 2 || found[0].DedupKey != "goes on" || found[1].DedupKey != "longer" {
		t.Errorf("%+v, %v", found, err)
	}
}

// An open page has to hear of the commit, too.
func TestSetRef(t *testing.T) {
	s := openTestStore(t)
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

func TestAmend(t *testing.T) {
	s := openTestStore(t)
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
	s.OnChange(func(e model.Event, _ bool) { notified = append(notified, e) })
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

// Commits are stored as the source writes them: Flux shortens those of charts.
func TestEventsByCommit(t *testing.T) {
	s := openTestStore(t)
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
