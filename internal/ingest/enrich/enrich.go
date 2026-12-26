// Package enrich turns the changed files of a merged change into real path facts,
// which path rules infer an env from, and image-tag bumps, the link between a tag
// and a manifests revision that `wtc where` follows. Only the matched values are
// kept, never diffs or files.
package enrich

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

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

// ImageBump is one image-tag change found in a yaml file.
type ImageBump struct {
	File string `json:"file,omitempty"`
	Old  string `json:"old,omitempty"`
	New  string `json:"new"` // "" = the file changed, and what it sets can't be told
	// What the file says or else the rules say about it alone, as a change can touch
	// several places. A nil Env means they weren't asked, "" that they gave none.
	Env     *string `json:"env,omitempty"`
	Service string  `json:"service,omitempty"`
	// Image is the name next to the version, set only where it decides whether the
	// version counts: it has to be the service's.
	Image string `json:"image,omitempty"`
}

// payload is what a merged change's event keeps of its files.
type payload struct {
	ImageBumps []ImageBump `json:"image_bumps"`
}

// Apply records what a change says on ef. An incomplete list of files is one that rules
// must read as unknown. own are the user's image patterns. An error is about files that
// couldn't be understood; all the rest is recorded.
func Apply(ef *normalize.EventFacts, c Change, own *Patterns) error {
	paths := make([]string, 0, len(c.Files))
	var bumps []ImageBump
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
			found = []ImageBump{{File: f.Name}}
		}
		bumps = append(bumps, found...)
	}
	ef.Facts.Paths, ef.Facts.PathsTruncated, ef.Facts.Named = paths, c.Truncated, named(bumps)
	return errors.Join(failed, keep(ef.Event, bumps))
}

// named lists the places that files name themselves.
func named(bumps []ImageBump) map[string][]model.Place {
	var out map[string][]model.Place
	for _, b := range bumps {
		p := model.Place{Service: b.Service}
		if b.Env != nil {
			p.Env = *b.Env
		}
		if p == (model.Place{}) || slices.Contains(out[b.File], p) {
			continue
		}
		if out == nil {
			out = map[string][]model.Place{}
		}
		out[b.File] = append(out[b.File], p)
	}
	return out
}

func keep(ev *model.Event, bumps []ImageBump) error {
	if len(bumps) == 0 {
		ev.Payload = ""
		return nil
	}
	b, err := json.Marshal(payload{bumps})
	if err != nil {
		return fmt.Errorf("encode bumps: %w", err)
	}
	ev.Payload = string(b)
	return nil
}

// Recorded lists the image-tag changes that an event's payload carries.
func Recorded(ev *model.Event) []ImageBump {
	if !strings.Contains(ev.Payload, `"image_bumps"`) {
		return nil
	}
	var p payload
	if err := json.Unmarshal([]byte(ev.Payload), &p); err != nil {
		return nil // not a payload of ours
	}
	return p.ImageBumps
}

// Place gives every image-tag change the env and service that the rules find for
// its file alone. The event has only one of each, from the first rules that match any
// of the files. It has to run before the rules fill the event.
//
// It also drops the versions of images that aren't the service's, or of which that
// can't be told.
func Place(rules *normalize.EngineHolder, ef normalize.EventFacts) error {
	bumps := Recorded(ef.Event)
	if len(bumps) == 0 {
		return nil
	}
	infer := func(b ImageBump, f normalize.Facts) (model.Event, error) {
		ev := *ef.Event
		if b.Env != nil {
			ev.Env = *b.Env
		}
		ev.Service = cmp.Or(b.Service, ev.Service)
		err := rules.Infer(&ev, f)
		return ev, err
	}
	whole, failed := infer(ImageBump{}, ef.Facts)
	facts := ef.Facts
	facts.PathsTruncated = false // this one file is known
	var kept []ImageBump
	for _, b := range bumps {
		facts.Paths = []string{b.File}
		at, err := infer(b, facts)
		if err != nil {
			failed = err
		} else {
			b.Service = at.Service
			if b.Env == nil {
				b.Env = &at.Env
			}
		}
		service := cmp.Or(at.Service, whole.Service)
		if b.Image == "" || at.Env != "" && service != "" && fits(b.Image, service, ef.Facts.Repo) {
			kept = append(kept, b)
		}
	}
	return errors.Join(failed, keep(ef.Event, kept))
}
