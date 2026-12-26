package enrich

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// ImagePattern is a way to write an image version that wtc doesn't know by itself.
// Key and Regex say what a line looks like, Path where it is in the file. One of them
// is set.
type ImagePattern struct {
	// Key is the name before a ":" or "=", as in YAML, JSON, TOML, HCL and .env files.
	Key string `yaml:"key" json:"key,omitempty"`
	// Regex is matched against each line and has a group named tag. It can have groups
	// named env and service.
	Regex string `yaml:"regex" json:"regex,omitempty"`
	// Path leads to the version in a YAML or JSON file, such as "{env}.image.tag".
	Path string `yaml:"path" json:"path,omitempty"`
	// Files are globs of the files to look in. Empty = all YAML files. A Path needs them.
	Files []string `yaml:"files" json:"files,omitempty"`
	// Names are what the environments and services in the file are called elsewhere, for
	// those that have another name. An empty one means that it's none.
	Names map[string]string `yaml:"names" json:"names,omitempty"`
}

// Patterns are compiled ImagePatterns. They add to the built-in ones, and a nil
// *Patterns adds nothing.
type Patterns struct{ all []pattern }

type pattern struct {
	line              *regexp.Regexp
	tag, env, service int  // the groups with these, -1 = none
	path              path // instead of line
	files             []*regexp.Regexp
	names             map[string]string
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
	c := pattern{env: -1, service: -1, names: p.Names}
	named := false
	switch {
	case p.Key != "" && p.Regex != "", p.Path != "" && p.Key+p.Regex != "":
		return c, errors.New("has more than one of key, regex and path")
	case p.Path != "":
		var err error
		if c.path, err = parsePath(p.Path); err != nil {
			return c, fmt.Errorf("path: %w", err)
		}
		if len(p.Files) == 0 {
			return c, errors.New("needs files, since wtc reads them whole for a path")
		}
		named = c.path.has("env") || c.path.has("service")
	case p.Key != "":
		var err error
		if c.line, err = regexp.Compile(`^(?:export\s+)?["']?` + regexp.QuoteMeta(p.Key) + `["']?\s*[:=]\s*` + value); err != nil {
			return c, err
		}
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
		c.env, c.service = re.SubexpIndex("env"), re.SubexpIndex("service")
		named = c.env >= 0 || c.service >= 0
	default:
		return c, errors.New("needs a key, a regex or a path")
	}
	if len(p.Names) > 0 && !named {
		return c, errors.New("names is for {env} and {service}, or groups with these names in a regex")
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

// of returns the patterns for one file: those for its lines, or those with a path.
func (p *Patterns) of(file string, paths bool) []pattern {
	if p == nil {
		return nil
	}
	var out []pattern
	for _, c := range p.all {
		if (c.path != nil) != paths {
			continue
		}
		if len(c.files) == 0 && isYAML(file) || slices.ContainsFunc(c.files, func(re *regexp.Regexp) bool { return re.MatchString(file) }) {
			out = append(out, c)
		}
	}
	return out
}

// names are the environment and the service that a file gives a version, "" = none.
type names struct{ env, service string }

// place fills in what a change says about its environment and service, by the names
// that they have elsewhere.
func (p pattern) place(b *model.ImageBump, n names) {
	known := func(name string) string {
		if other, ok := p.names[name]; ok {
			return other
		}
		return name
	}
	if n.env != "" {
		env := known(n.env)
		b.Env = &env
	}
	b.Service = known(n.service)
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
