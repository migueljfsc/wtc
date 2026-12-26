package store

import (
	"fmt"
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
		Applied: "a", Values: "b", AppliedAt: at, Waiting: 2, Last: "c", Running: "d",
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

func TestSetManifestsCommit(t *testing.T)   { testSetManifestsCommit(t, openTestStore(t)) }
func TestPGSetManifestsCommit(t *testing.T) { testSetManifestsCommit(t, openTestPG(t)) }

func testSetManifestsCommit(t *testing.T, s *Store) {
	const digest = "apps@latest@sha256:85089a70"
	for i, tt := range []struct{ ref, artifact, commit, wantRef, wantArtifact string }{
		{"", digest, "new", "new", ""},
		{"", digest, "", "", digest},
		{"old", digest, "new", "old", digest},
		{"", "api@2.0.0", "new", "", "api@2.0.0"},
		{"old", "", "new", "old", ""},
	} {
		id, _, err := s.Ingest(t.Context(), testEvent(fmt.Sprintf("flux:m%d", i), time.Now(), func(e *model.Event) { e.Ref, e.Artifact = tt.ref, tt.artifact }))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetManifestsCommit(t.Context(), id, tt.commit); err != nil {
			t.Fatal(err)
		}
		if e, err := s.EventByID(t.Context(), id); err != nil || e.Ref != tt.wantRef || e.Artifact != tt.wantArtifact {
			t.Errorf("%+v: ref %q, artifact %q, %v", tt, e.Ref, e.Artifact, err)
		}
	}
	if err := s.SetManifestsCommit(t.Context(), "gone", "new"); err != nil {
		t.Error(err)
	}
}
