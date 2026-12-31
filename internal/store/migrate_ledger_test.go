package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/dsn"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// The copy of a file can be repeated, and answers queries.
func TestMigrateLedger(t *testing.T) {
	if testdb.Backend() == dsn.SQLite {
		t.Skip("only for database servers")
	}
	ctx := context.Background()

	// Build a small sqlite ledger.
	path := filepath.Join(t.TempDir(), "wtc.db")
	src, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		if _, _, err := src.Ingest(ctx, testEvent(filterKey("mig", i), now.Add(time.Duration(i)*time.Minute), func(e *model.Event) {
			if i == 0 {
				e.Places = []model.Place{{Env: "dev", Service: "api"}, {Env: "prod", Service: "api"}}
			}
			if i == 1 { // as a version stored it that didn't know removals
				e.Source, e.Kind, e.DedupKey = model.SourceFlux, model.KindDeploy, "flux:dev:HelmRelease/apps/api:2.0.0:UninstallSucceeded:"
			}
		})); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := src.Ingest(ctx, testEvent("gone", now.Add(-48*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if err := src.SetPollWatermark(ctx, "acme/api", "runs", now); err != nil {
		t.Fatal(err)
	}
	if err := src.SetConfigOverride(ctx, "rules", `[]`); err != nil {
		t.Fatal(err)
	}
	if err := src.SaveRelease(ctx, model.Release{Cluster: "prod", Namespace: "apps", Name: "api", Running: "abc", Chart: "c1", Prior: "p1", Waiting: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.NoteReconciler(ctx, "prod", "Kustomization/shop/api", time.Minute, now); err != nil {
		t.Fatal(err)
	}
	if err := src.NoteBlocked(ctx, model.Blocked{Cluster: "prod", Object: "Kustomization/shop/web", Heard: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.SaveGitTags(ctx, []model.GitTag{{Source: model.SourceGitHub, Repo: "acme/api", Name: "v1.0.0", Commit: "aaa1111"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Retain(ctx, now, 24*time.Hour, 0, nil, nil); err != nil { // deletes "gone"
		t.Fatal(err)
	}
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}

	backend, address := testdb.New(t)
	res, err := MigrateLedger(ctx, path, address)
	if err != nil {
		t.Fatal(err)
	}
	if res.Events != 3 || res.Watermarks != 1 || res.Overrides != 1 {
		t.Fatalf("migrate = %+v, want 3/1/1", res)
	}

	// Idempotent re-run: everything skips.
	res2, err := MigrateLedger(ctx, path, address)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Events != 0 || res2.EventsSkipped != 3 {
		t.Fatalf("re-run = %+v, want 0 copied / 3 skipped", res2)
	}

	// The migrated ledger answers queries.
	dst, err := Connect(backend, address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()
	evs, _, err := dst.ListEvents(ctx, Filter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 3 {
		t.Errorf("migrated events = %d, want 3", len(evs))
	}
	if evs, _, err := dst.ListEvents(ctx, Filter{Envs: []string{"prod"}}); err != nil || len(evs) != 1 {
		t.Errorf("%d events in prod, want 1 (%v)", len(evs), err)
	}
	if evs, _, err := dst.ListEvents(ctx, Filter{Kinds: []string{"removal"}}); err != nil || len(evs) != 1 {
		t.Errorf("%d removals, want 1 (%v)", len(evs), err)
	}
	wm, err := dst.PollWatermark(ctx, "acme/api", "runs")
	if err != nil || wm.IsZero() {
		t.Errorf("migrated watermark = %s err=%v", wm, err)
	}
	if since, err := dst.CompleteSince(ctx); err != nil || since.IsZero() {
		t.Errorf("migrated: complete since %s err=%v", since, err)
	}
	if r, err := dst.Release(ctx, "prod", "apps", "api"); err != nil || r.Running != "abc" || r.Chart != "c1" || r.Prior != "p1" || r.Waiting != 1 {
		t.Errorf("migrated release = %+v err=%v", r, err)
	}
	if all, err := dst.Reconcilers(ctx); err != nil || len(all) != 1 || all[0].Every != time.Minute {
		t.Errorf("migrated reconcilers = %+v err=%v", all, err)
	}
	if all, err := dst.Blocked(ctx); err != nil || len(all) != 1 || all[0].Object != "Kustomization/shop/web" {
		t.Errorf("migrated blocked = %+v err=%v", all, err)
	}
	if all, err := dst.GitTags(ctx); err != nil || len(all) != 1 || all[0].Commit != "aaa1111" {
		t.Errorf("migrated git tags = %+v err=%v", all, err)
	}
}

// filterKey builds distinct dedup keys in loops.
func filterKey(prefix string, i int) string {
	return prefix + ":" + string(rune('a'+i))
}
