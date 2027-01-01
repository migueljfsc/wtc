// Package enrich turns the changed files of a merged change into real path facts,
// which path rules infer an env from, and image-tag bumps, the link between a tag
// and a manifests revision that `wtc where` follows. Only the matched values are
// kept, never diffs or files.
package enrich

import (
	"errors"
	"fmt"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// File is one changed file and its unified diff; the diff is empty for binary
// or very large files.
type File struct {
	Name string
	Diff string
}

// Change is what a merged pull request did to files.
type Change struct {
	Files     []File
	Truncated bool // Files isn't all of them
	// Read returns a whole file as it was after the change. It is asked for those that
	// a pattern has a path for.
	Read func(file string) ([]byte, error)
}

// ReadError is a file that couldn't be read. Another try may help.
type ReadError struct{ error }

func (e *ReadError) Unwrap() error { return e.error }

// Apply records what a change says on ef. An incomplete list of files is one that rules
// must read as unknown. own are the user's image patterns. An error is about files that
// couldn't be understood; all the rest is recorded.
func Apply(ef *normalize.EventFacts, c Change, own *Patterns) error {
	paths := make([]string, 0, len(c.Files))
	var bumps []model.ImageBump
	var failed error
	for _, f := range c.Files {
		paths = append(paths, f.Name)
		found, read, err := inPaths(f, c.Read, own)
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("look for image tags in %s: %w", f.Name, err))
		}
		if !read {
			found = Bumps(f, own)
		}
		if err != nil && len(found) == 0 {
			found = []model.ImageBump{{File: f.Name}}
		}
		bumps = append(bumps, found...)
	}
	ef.Facts.Paths, ef.Facts.PathsTruncated, ef.Facts.FilesRead, ef.Facts.ImageBumps = paths, c.Truncated, !c.Truncated, bumps
	return failed
}
