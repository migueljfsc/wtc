package github

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
)

// Golden shape test: the real captured /pulls/{n}/files response decodes and
// yields paths (motorcycle-journey PR #1: two workflow files, no yaml bumps).
func TestGoldenPRFilesShape(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(fixtureDir, "pull_request_files.json"))
	if err != nil {
		t.Fatal(err)
	}
	var files []prFile
	if err := json.Unmarshal(raw, &files); err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2", len(files))
	}
	for _, f := range files {
		if f.Filename == "" || f.Status == "" || f.Patch == "" {
			t.Errorf("file missing fields: %+v", f)
		}
		if bumps := enrich.Bumps(enrich.File{Name: f.Filename, Diff: f.Patch}, nil); bumps != nil {
			t.Errorf("workflow file yielded bumps: %+v", bumps)
		}
	}
}
