// Package enrich turns the changed files of a merged change into real path facts,
// which path rules infer an env from, and image-tag bumps, the link between a tag
// and a manifests revision that `wtc where` follows. Only the matched values are
// kept, never diff bodies.
package enrich

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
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

// ImageBump is one image-tag change found in a yaml file.
type ImageBump struct {
	File string `json:"file,omitempty"`
	Old  string `json:"old,omitempty"`
	New  string `json:"new"`
	// What the rules say about the file by itself, as a change can touch several
	// places. A nil Env means they weren't asked, "" that they gave none.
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

// Apply records what files say on ef. truncated marks an incomplete file list,
// which rules must read as unknown. own are the user's image patterns.
func Apply(ef *normalize.EventFacts, files []File, truncated bool, own *Patterns) error {
	paths := make([]string, 0, len(files))
	var bumps []ImageBump
	for _, f := range files {
		paths = append(paths, f.Name)
		bumps = append(bumps, Bumps(f, own)...)
	}
	ef.Facts.Paths, ef.Facts.PathsTruncated = paths, truncated
	return keep(ef.Event, bumps)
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
	infer := func(f normalize.Facts) (model.Event, error) {
		ev := *ef.Event
		err := rules.Infer(&ev, f)
		return ev, err
	}
	whole, failed := infer(ef.Facts)
	facts := ef.Facts
	facts.PathsTruncated = false // this one file is known
	var kept []ImageBump
	for _, b := range bumps {
		facts.Paths = []string{b.File}
		at, err := infer(facts)
		if err != nil {
			failed = err
		} else {
			b.Env, b.Service = &at.Env, at.Service
		}
		service := cmp.Or(at.Service, whole.Service)
		if b.Image == "" || at.Env != "" && service != "" && fits(b.Image, service, ef.Facts.Repo) {
			kept = append(kept, b)
		}
	}
	return errors.Join(failed, keep(ef.Event, kept))
}
