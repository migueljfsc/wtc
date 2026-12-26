package poll

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// Sweeps overlap by an hour, and the files of a merged change don't move any more.
func TestEnrichReadsAChangeOnce(t *testing.T) {
	patterns := func() *enrich.Patterns {
		p, err := enrich.NewPatterns([]enrich.ImagePattern{{Path: "{env}", Files: []string{"*.yaml"}}})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	images := enrich.NewPatternsHolder(patterns())
	p := &Poller{Images: images, Log: slog.New(slog.DiscardHandler)}
	lists, files := 0, 0
	var listed, read error
	text := "prod: v2"
	sweep := func(id string) (normalize.EventFacts, error) {
		t.Helper()
		ef := normalize.EventFacts{Event: &model.Event{}}
		err := p.Enrich(&ef, id, func() (enrich.Change, error) {
			lists++
			return enrich.Change{
				Files: []enrich.File{{Name: "versions.yaml", Diff: "@@ -1 +1 @@\n-prod: v1\n+prod: v2"}},
				Read:  func(string) ([]byte, error) { files++; return []byte(text), read },
			}, listed
		})
		return ef, err
	}
	const want = `{"image_bumps":[{"file":"versions.yaml","old":"v1","new":"v2","env":"prod"}]}`
	expect := func(what, id string, wantLists, wantFiles int, wantPayload string) {
		t.Helper()
		lists, files = 0, 0
		ef, err := sweep(id)
		if failed := wantPayload != want && wantLists > 0; failed != (err != nil) {
			t.Errorf("%s: %v", what, err) // told once, not on every sweep
		}
		if lists != wantLists || files != wantFiles {
			t.Errorf("%s: %d lists and %d files, want %d and %d", what, lists, files, wantLists, wantFiles)
		}
		var got model.Event
		if err := got.SetImageBumps(ef.Facts.ImageBumps); err != nil || got.Payload != wantPayload {
			t.Errorf("%s: %s, %v", what, got.Payload, err)
		}
		if wantPayload == want && len(ef.Facts.Paths) != 1 {
			t.Errorf("%s: %+v", what, ef.Facts)
		}
	}
	expect("the first sweep", "a", 1, 1, want)
	expect("the next one", "a", 0, 0, want)
	expect("another change", "b", 1, 1, want)

	images.Swap(patterns())
	expect("new patterns", "a", 1, 1, want)

	const unknown = `{"image_bumps":[{"file":"versions.yaml","new":""}]}`
	read = errors.New("HTTP 502")
	expect("a file isn't there", "c", 1, 1, unknown)
	expect("still not", "c", 1, 1, unknown)
	read = nil
	expect("now it is", "c", 1, 1, want)

	text = "{{ prod: v2"
	expect("no YAML", "d", 1, 1, unknown)
	expect("nor will it be", "d", 0, 0, unknown)

	listed = errors.New("HTTP 502")
	expect("no list of files", "e", 1, 0, "")
	expect("another try", "e", 1, 0, "")
	listed, text = nil, "prod: v2"

	p.known["a"].used = time.Now().Add(-2 * Overlap)
	expect("others go on", "f", 1, 1, want)
	if _, kept := p.known["a"]; kept {
		t.Error("a change that no sweep sees any more is still remembered")
	}
}
