package store

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestBroadcast(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	sub := s.Subscribe()
	defer s.Unsubscribe(sub)

	// A new event is broadcast.
	if _, _, err := s.Ingest(ctx, testEvent("b:1", now)); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	select {
	case got := <-sub:
		if got.DedupKey != "b:1" {
			t.Fatalf("broadcast event = %q, want b:1", got.DedupKey)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected a broadcast for the new event")
	}

	// A re-ingested duplicate (deduped) must NOT broadcast — no live flooding
	// from poller sweeps / redeliveries.
	if _, deduped, err := s.Ingest(ctx, testEvent("b:1", now)); err != nil || !deduped {
		t.Fatalf("duplicate ingest: deduped=%v err=%v", deduped, err)
	}
	select {
	case got := <-sub:
		t.Fatalf("duplicate must not broadcast, got %q", got.DedupKey)
	case <-time.After(200 * time.Millisecond):
	}
}

// A build that finishes or an alert that resolves changes a row it already has.
// Live views need that as much as a new row.
func TestBroadcastStatusChange(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	started := testEvent("b:1", now, func(e *model.Event) { e.Status = model.StatusStarted })
	if _, _, err := s.Ingest(ctx, started); err != nil {
		t.Fatal(err)
	}

	sub := s.Subscribe()
	defer s.Unsubscribe(sub)
	if _, _, err := s.Ingest(ctx, testEvent("b:1", now.Add(time.Minute), func(e *model.Event) {
		e.Status = model.StatusSucceeded
		e.Env = "" // the stored row knows it
		e.Payload = `{"large":"body"}`
	})); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-sub:
		if got.ID != started.ID || got.Status != model.StatusSucceeded || got.Env != "dev" {
			t.Errorf("broadcast %s %s env=%q, want the updated row %s", got.ID, got.Status, got.Env, started.ID)
		}
		if got.Payload != "" {
			t.Error("the raw payload must not be broadcast")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no broadcast for a status change")
	}
}

// A sender that hangs up doesn't undo the write. Its retry is a duplicate, so
// this is the only chance to tell anyone about the event.
func TestNotifyAfterCallerLeft(t *testing.T) {
	s := openTestStore(t)
	var notified atomic.Int32
	s.SetNotifyFunc(func(model.Event, bool) { notified.Add(1) })

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	for i := range 200 {
		_, _, _ = s.Ingest(gone, testEvent(fmt.Sprintf("gone:%d", i), time.Now()))
	}
	if _, _, err := s.Ingest(context.Background(), testEvent("last", time.Now())); err != nil {
		t.Fatal(err)
	}
	stored, _, err := s.ListEvents(context.Background(), Filter{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if got := int(notified.Load()); got != len(stored) {
		t.Errorf("notified about %d of %d stored events", got, len(stored))
	}
}
