package enrich

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/migueljfsc/wtc/internal/normalize"
)

// ImagePattern is a way to write an image version that wtc doesn't know by itself.
// Either Key or Regex says what a line looks like.
type ImagePattern struct {
	// Key is the name before a ":" or "=", as in YAML, JSON, TOML, HCL and .env files.
	Key string `yaml:"key" json:"key,omitempty"`
	// Regex is matched against each line and has a group named tag.
	Regex string `yaml:"regex" json:"regex,omitempty"`
	// Files are globs of the files to look in. Empty = all YAML files.
	Files []string `yaml:"files" json:"files,omitempty"`
}

// Patterns are compiled ImagePatterns. They add to the built-in ones, and a nil
// *Patterns adds nothing.
type Patterns struct{ all []pattern }

type pattern struct {
	line  *regexp.Regexp
	tag   int // the group with the version
	files []*regexp.Regexp
}

// value is what follows a key: quoted or not, with a comma or a comment after it.
const value = `["']?([^\s"',]+)["']?\s*,?\s*(?:#.*)?$`

// NewPatterns compiles patterns; the first bad one is an error.
func NewPatterns(patterns []ImagePattern) (*Patterns, error) {
	out := &Patterns{}
	for i, p := range patterns {
		c, err := compile(p)
		if err != nil {
			return nil, fmt.Errorf("image_patterns[%d]: %w", i, err)
		}
		out.all = append(out.all, c)
	}
	return out, nil
}

func compile(p ImagePattern) (pattern, error) {
	var c pattern
	switch {
	case p.Key != "" && p.Regex != "":
		return c, errors.New("has both a key and a regex")
	case p.Key != "":
		c.line = regexp.MustCompile(`^(?:export\s+)?["']?` + regexp.QuoteMeta(p.Key) + `["']?\s*[:=]\s*` + value)
		c.tag = 1
	case p.Regex != "":
		re, err := regexp.Compile(p.Regex)
		if err != nil {
			return c, err
		}
		c.line, c.tag = re, re.SubexpIndex("tag")
		if c.tag < 0 {
			return c, errors.New("missing (?P<tag>...) capture group")
		}
	default:
		return c, errors.New("needs either a key or a regex")
	}
	for i, glob := range p.Files {
		if glob == "" {
			return c, fmt.Errorf("files[%d] is empty", i)
		}
		re, err := normalize.CompileGlob(glob)
		if err != nil {
			return c, fmt.Errorf("files[%d]: %w", i, err)
		}
		c.files = append(c.files, re)
	}
	return c, nil
}

// of returns the patterns for one file.
func (p *Patterns) of(file string) []pattern {
	if p == nil {
		return nil
	}
	var out []pattern
	for _, c := range p.all {
		if len(c.files) == 0 && isYAML(file) || slices.ContainsFunc(c.files, func(re *regexp.Regexp) bool { return re.MatchString(file) }) {
			out = append(out, c)
		}
	}
	return out
}

func isYAML(file string) bool {
	return strings.HasSuffix(file, ".yaml") || strings.HasSuffix(file, ".yml")
}

// PatternsHolder lets the patterns change while the pollers run. A nil holder has none.
type PatternsHolder struct{ p atomic.Pointer[Patterns] }

// NewPatternsHolder returns a holder of p.
func NewPatternsHolder(p *Patterns) *PatternsHolder {
	h := &PatternsHolder{}
	h.p.Store(p)
	return h
}

// Load returns the current patterns.
func (h *PatternsHolder) Load() *Patterns {
	if h == nil {
		return nil
	}
	return h.p.Load()
}

// Swap puts new patterns to work.
func (h *PatternsHolder) Swap(p *Patterns) { h.p.Store(p) }
