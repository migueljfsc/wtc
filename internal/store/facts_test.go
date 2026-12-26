package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// TestFactsPersistAcrossUpsert: the facts column survives ingest, and a
// status-advancing re-ingest WITHOUT facts (e.g. an older-format replay)
// never blanks what was recorded.
func TestFactsPersistAcrossUpsert(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "wtc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	base := model.Event{
		TS: time.Now().UTC(), IngestedAt: time.Now().UTC(),
		Source: model.SourceGitHub, Kind: model.KindDeploy,
		Title: "deploy", DedupKey: "facts:1",
		Facts: `{"facts":{"source":"github"},"preset":{"kind":"deploy"}}`,
	}

	first := base
	first.ID = model.NewID()
	first.Status = model.StatusStarted
	if _, _, err := st.Ingest(context.Background(), &first); err != nil {
		t.Fatal(err)
	}

	second := base
	second.ID = model.NewID()
	second.Status = model.StatusSucceeded
	second.Facts = "" // completion arrives without facts
	if _, deduped, err := st.Ingest(context.Background(), &second); err != nil || !deduped {
		t.Fatalf("second ingest: deduped=%v err=%v", deduped, err)
	}

	events, _, err := st.ListEvents(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("rows = %d, want 1", len(events))
	}
	if events[0].Status != model.StatusSucceeded {
		t.Errorf("status = %s, want succeeded", events[0].Status)
	}
	if events[0].Facts != base.Facts {
		t.Errorf("facts = %q, want the recorded ones preserved", events[0].Facts)
	}
}

// A webhook tells of a merge before the poller has read its files.
func TestRepeatFillsWhatIsMissing(t *testing.T)   { testRepeatFills(t, openTestStore(t)) }
func TestPGRepeatFillsWhatIsMissing(t *testing.T) { testRepeatFills(t, openTestPG(t)) }

func testRepeatFills(t *testing.T, st *Store) {
	t.Helper()
	transitions := 0
	st.SetNotifyFunc(func(_ model.Event, transitioned bool) {
		if transitioned {
			transitions++
		}
	})
	const (
		unknown  = `{"facts":{"paths_truncated":true}}`
		files    = `{"facts":{"paths":["prod/a"]}}`
		versions = `{"facts":{"paths":["prod/a"],"image_bumps":[{"new":"v2"}]}}`
	)
	ts := time.Date(2026, 7, 14, 9, 0, 0, 0, time.UTC)
	put := func(facts string, mut func(*model.Event)) *model.Event {
		t.Helper()
		ev := &model.Event{
			ID: model.NewID(), TS: ts, IngestedAt: ts, Source: model.SourceGitHub, Kind: model.KindMerge,
			Status: model.StatusSucceeded, Service: "api", Title: "first", DedupKey: "fill:1", Facts: facts,
		}
		if mut != nil {
			mut(ev)
		}
		id, _, err := st.Ingest(t.Context(), ev)
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.EventByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	put(unknown, func(e *model.Event) { e.Actor, e.Env = "ann", "main" })
	if e := put(versions, func(e *model.Event) { e.Status, e.Env, e.Payload = model.StatusFailed, "dev", `{"no":1}` }); e.Env != "main" || e.Payload != "" {
		t.Errorf("another outcome filled it: %+v", e)
	}
	if e := put(unknown, func(e *model.Event) { e.Env = "dev" }); e.Env != "main" {
		t.Errorf("filled by one that knows no more: %+v", e)
	}
	// The rules can say something else about the files than about the repo alone.
	e := put(files, func(e *model.Event) { e.TS, e.Title, e.Env, e.Service = ts.Add(time.Hour), "second", "prod", "web" })
	if e.Env != "prod" || e.Service != "web" || e.Facts != files {
		t.Errorf("not filled: %+v", e)
	}
	if e.Actor != "ann" || e.Title != "first" || !e.TS.Equal(ts) {
		t.Errorf("overwritten: %+v", e)
	}
	// New image patterns find versions in files that are known.
	both := []model.Place{{Env: "staging", Service: "web"}, {Env: "prod", Service: "web"}}
	if e = put(versions, func(e *model.Event) { e.Env, e.Service, e.Payload, e.Places = "staging", "web", `{"a":1}`, both }); e.Payload != `{"a":1}` || e.Facts != versions || len(e.Places) != 2 {
		t.Errorf("versions not filled: %+v", e)
	}
	for _, facts := range []string{unknown, files, versions, ""} {
		if again := put(facts, func(e *model.Event) { e.Env, e.Payload = "dev", `{"b":1}` }); again.Env != "staging" || again.Payload != `{"a":1}` || again.Facts != versions {
			t.Errorf("filled again by %s: %+v", facts, again)
		}
	}
	if transitions != 0 {
		t.Errorf("%d notifications", transitions)
	}
}
