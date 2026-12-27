package store

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/migueljfsc/wtc/internal/metrics"
)

func TestWriteMetrics(t *testing.T) {
	s := openTestStore(t)
	errors, waiting := testutil.ToFloat64(metrics.WriteErrors), testutil.ToFloat64(metrics.WritesWaiting)
	ingest := func(ctx context.Context, key string) error {
		_, _, err := s.Ingest(ctx, testEvent(key, time.Now()))
		return err
	}
	if err := ingest(t.Context(), "m:1"); err != nil {
		t.Fatal(err)
	}
	if n := testutil.ToFloat64(metrics.WriteErrors) - errors; n != 0 {
		t.Errorf("%v errors after a good write", n)
	}
	if _, err := s.writeDB.ExecContext(t.Context(), `DROP TABLE events`); err != nil {
		t.Fatal(err)
	}
	if err := ingest(t.Context(), "m:2"); err == nil {
		t.Fatal("stored in a table that is gone")
	}
	if n := testutil.ToFloat64(metrics.WriteErrors) - errors; n != 1 {
		t.Errorf("%v errors, want 1", n)
	}

	// Those who give up don't wait any more.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for range 50 {
		_ = ingest(gone, "m:3")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if n := testutil.ToFloat64(metrics.WritesWaiting) - waiting; n != 0 {
		t.Errorf("%v writes waiting", n)
	}
}
