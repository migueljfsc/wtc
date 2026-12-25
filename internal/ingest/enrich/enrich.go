// Package enrich turns the changed files of a merged change into real path facts,
// which path rules infer an env from, and image-tag bumps, the link between a tag
// and a manifests revision that `wtc where` follows. Only the matched values are
// kept, never diff bodies.
package enrich

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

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
}

// bumpPatterns find a tag in one line: kustomize newTag and plain yaml tag keys,
// with or without a comment after it (Flux image automation needs one).
var bumpPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^\s*newTag:\s*["']?(\S+?)["']?\s*(?:\s#.*)?$`),
	regexp.MustCompile(`^\s*tag:\s*["']?(\S+?)["']?\s*(?:\s#.*)?$`),
}

// Apply records what files say on ef. truncated marks an incomplete file list,
// which rules must read as unknown.
func Apply(ef *normalize.EventFacts, files []File, truncated bool) error {
	paths := make([]string, 0, len(files))
	var bumps []ImageBump
	for _, f := range files {
		paths = append(paths, f.Name)
		bumps = append(bumps, Bumps(f)...)
	}
	ef.Facts.Paths, ef.Facts.PathsTruncated = paths, truncated
	if len(bumps) == 0 {
		return nil
	}
	payload, err := json.Marshal(map[string]any{"image_bumps": bumps})
	if err != nil {
		return fmt.Errorf("encode bumps: %w", err)
	}
	ef.Event.Payload = string(payload)
	return nil
}

// Bumps finds the image tags a yaml file's diff adds, paired in order with the
// ones it removes.
func Bumps(f File) []ImageBump {
	if f.Diff == "" || (!strings.HasSuffix(f.Name, ".yaml") && !strings.HasSuffix(f.Name, ".yml")) {
		return nil
	}
	var olds, news []string
	for _, line := range strings.Split(f.Diff, "\n") {
		if len(line) < 2 || (line[0] != '+' && line[0] != '-') || strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			continue
		}
		for _, re := range bumpPatterns {
			m := re.FindStringSubmatch(line[1:])
			if m == nil {
				continue
			}
			if line[0] == '+' {
				news = append(news, m[1])
			} else {
				olds = append(olds, m[1])
			}
			break
		}
	}
	var bumps []ImageBump
	for i, n := range news {
		b := ImageBump{File: f.Name, New: n}
		if i < len(olds) {
			b.Old = olds[i]
		}
		bumps = append(bumps, b)
	}
	return bumps
}
