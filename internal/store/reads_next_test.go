package store

import (
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func testNextSuccess(t *testing.T, s *Store) {
	t0 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	put := func(key string, min int, mut func(*model.Event)) model.Event {
		ev := testEvent(key, t0.Add(time.Duration(min)*time.Minute), func(e *model.Event) {
			e.Kind, e.Status, e.Env, e.Service, e.Cluster = model.KindDeploy, model.StatusSucceeded, "prod", "api", "eu"
		}, mut)
		if _, _, err := s.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
		return *ev
	}
	same := func(*model.Event) {}
	put("before", -5, same)
	failed := put("failed", 0, func(e *model.Event) { e.Status = model.StatusFailed })
	put("failed again", 1, func(e *model.Event) { e.Status = model.StatusFailed })
	put("other env", 2, func(e *model.Event) { e.Env = "dev" })
	put("other service", 3, func(e *model.Event) { e.Service = "web" })
	put("other kind", 4, func(e *model.Event) { e.Kind = model.KindBuild })
	put("other cluster", 5, func(e *model.Event) { e.Cluster = "us" })
	put("rollback", 6, func(e *model.Event) { e.Kind = model.KindRollback })
	last := put("later", 7, same)

	next := func(e model.Event) string {
		t.Helper()
		got, err := s.NextSuccess(t.Context(), e)
		if err != nil {
			t.Fatal(err)
		}
		if got == nil {
			return ""
		}
		return got.DedupKey
	}
	if got := next(failed); got != "rollback" {
		t.Errorf("got %q, want the first that worked in the same place", got)
	}
	failed.Cluster = ""
	if got := next(failed); got != "other cluster" {
		t.Errorf("cluster unknown: got %q", got)
	}
	if got := next(last); got != "" {
		t.Errorf("after the last one: got %q", got)
	}
}

func TestNextSuccess(t *testing.T)   { testNextSuccess(t, openTestStore(t)) }
func TestPGNextSuccess(t *testing.T) { testNextSuccess(t, openTestPG(t)) }
