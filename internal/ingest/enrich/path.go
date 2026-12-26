package enrich

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/migueljfsc/wtc/internal/model"
)

// path leads to the versions in a YAML or JSON file, such as "{env}.image.tag".
type path []step

// step goes from a node to those below it: to the values of a mapping, or, without a
// key, to the items of a list.
type step struct {
	key   *regexp.Regexp // of the whole key, with a group named env or service for those
	where []condition    // what an item has to have
}

type condition struct {
	key   []string // below the item
	value *regexp.Regexp
}

const (
	maxPath = 200 // characters
	// maxFile keeps a huge file from filling the memory when it is parsed.
	maxFile = 1 << 20
	// maxNodes bounds the search: aliases can make a small file endless.
	maxNodes = 100_000
)

// parsePath reads a path. Its names are separated by dots: "{env}" and "{service}" take
// the name that is there, "*" is any, and quotes are for those with a dot. "[]" are the
// items of a list, and "[env={env},app=api]" those that have this. At the start, they are
// the documents of the file.
func parsePath(s string) (path, error) {
	if len(s) > maxPath {
		return nil, errors.New("too long")
	}
	var p path
	for rest := s; rest != "" || len(p) == 0; {
		if strings.HasPrefix(rest, "[") {
			inside, after, ok := strings.Cut(rest[1:], "]")
			if !ok {
				return nil, errors.New("missing ]")
			}
			st, err := itemsOf(inside)
			if err != nil {
				return nil, err
			}
			p, rest = append(p, st), after
			continue
		}
		if len(p) > 0 {
			if rest[0] != '.' {
				return nil, fmt.Errorf("a dot is missing before %q", rest)
			}
			rest = rest[1:]
		}
		var key *regexp.Regexp
		var err error
		if quoted, ok := strings.CutPrefix(rest, `"`); ok {
			name, after, ok := strings.Cut(quoted, `"`)
			if !ok {
				return nil, errors.New(`missing "`)
			}
			key, err = regexp.Compile(`^` + regexp.QuoteMeta(name) + `$`)
			rest = after
		} else {
			end := strings.IndexAny(rest, ".[")
			if end < 0 {
				end = len(rest)
			}
			if end == 0 {
				return nil, errors.New("empty name")
			}
			key, err = nameOf(rest[:end])
			rest = rest[end:]
		}
		if err != nil {
			return nil, err
		}
		p = append(p, step{key: key})
	}
	for _, group := range []string{"env", "service"} {
		if n := p.count(group); n > 1 {
			return nil, fmt.Errorf("{%s} is there twice", group)
		}
	}
	return p, nil
}

// itemsOf reads what is between the brackets of a list.
func itemsOf(s string) (step, error) {
	var st step
	if s == "" {
		return st, nil
	}
	for part := range strings.SplitSeq(s, ",") {
		key, value, ok := strings.Cut(part, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || key == "" || value == "" {
			return st, fmt.Errorf("[%s] isn't [], or [key=value] with commas between several", s)
		}
		re, err := nameOf(value)
		if err != nil {
			return st, err
		}
		st.where = append(st.where, condition{strings.Split(key, "."), re})
	}
	return st, nil
}

// nameOf compiles a name with placeholders in it.
func nameOf(s string) (*regexp.Regexp, error) {
	out, taken := `(?s)^`, false
	for rest := s; rest != ""; {
		i := strings.IndexAny(rest, "*{")
		if i < 0 {
			i = len(rest)
		}
		out += regexp.QuoteMeta(rest[:i])
		if rest = rest[i:]; rest == "" {
			break
		}
		if rest[0] == '*' {
			out, rest = out+`.*`, rest[1:]
			continue
		}
		group, after, ok := strings.Cut(rest[1:], "}")
		switch {
		case !ok:
			return nil, errors.New("missing }")
		case group != "env" && group != "service":
			return nil, fmt.Errorf("{%s} isn't {env} or {service}", group)
		case taken:
			return nil, errors.New("only one of {env} and {service} fits into a name, a regex can have both")
		}
		out, rest, taken = out+`(?P<`+group+`>.+)`, after, true
	}
	return regexp.Compile(out + `$`)
}

func (p path) count(group string) int {
	n := 0
	see := func(re *regexp.Regexp) {
		if re != nil && re.SubexpIndex(group) > 0 {
			n++
		}
	}
	for _, st := range p {
		see(st.key)
		for _, c := range st.where {
			see(c.value)
		}
	}
	return n
}

func (p path) has(group string) bool { return p.count(group) > 0 }

// hit is a version that a path leads to.
type hit struct {
	version
	names
	at string // the way there; items of a list count by what was asked of them
}

// search follows a path through a file.
type search struct {
	hits []hit
	left int // nodes that may still be looked at
}

var errEndless = errors.New("too many aliases or values")

func (s *search) look() error {
	if s.left--; s.left < 0 {
		return errEndless
	}
	return nil
}

func (s *search) follow(n *yaml.Node, p path, at hit) error {
	if err := s.look(); err != nil {
		return err
	}
	if n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if len(p) == 0 {
		if n.Kind == yaml.ScalarNode && n.Tag != "!!null" {
			if _, at.version = parseVersion(n.Value); at.version != (version{}) {
				s.hits = append(s.hits, at)
			}
		}
		return nil
	}
	st, rest := p[0], p[1:]
	switch n.Kind {
	case yaml.ScalarNode:
		// YAML in a string, as in a ConfigMap or the values of an Argo CD Application.
		inner, _ := parse(n.Value) // other strings lead nowhere
		for _, d := range inner {
			if d.Kind == yaml.MappingNode || d.Kind == yaml.SequenceNode {
				if err := s.follow(d, p, at); err != nil {
					return err
				}
			}
		}
	case yaml.MappingNode:
		if st.key == nil {
			return nil
		}
		return s.fields(n, map[string]bool{}, func(key string, value *yaml.Node) error {
			next, ok := at.matched(st.key, key)
			if !ok {
				return nil
			}
			next.at += "." + key
			return s.follow(value, rest, next)
		})
	case yaml.SequenceNode:
		if st.key != nil {
			return nil
		}
		for _, item := range n.Content {
			next, ok, err := s.fits(item, st.where, at)
			if err != nil {
				return err
			}
			if ok {
				if err := s.follow(item, rest, next); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// fits checks what a path asks of an item, and takes the names from it.
func (s *search) fits(item *yaml.Node, where []condition, at hit) (hit, bool, error) {
	at.at += "[]"
	for _, c := range where {
		value := item
		for _, key := range c.key {
			var below *yaml.Node
			if value.Kind == yaml.AliasNode {
				value = value.Alias
			}
			err := s.fields(value, map[string]bool{}, func(k string, v *yaml.Node) error {
				if k == key {
					below = v
				}
				return nil
			})
			if err != nil || below == nil {
				return at, false, err
			}
			value = below
		}
		if value.Kind == yaml.AliasNode {
			value = value.Alias
		}
		var ok bool
		if at, ok = at.matched(c.value, value.Value); value.Kind != yaml.ScalarNode || !ok {
			return at, false, nil
		}
		at.at += value.Value + ","
	}
	return at, true, nil
}

// matched compares a name and keeps what its placeholder stands for.
func (h hit) matched(re *regexp.Regexp, name string) (hit, bool) {
	m := re.FindStringSubmatch(name)
	if m == nil {
		return h, false
	}
	if i := re.SubexpIndex("env"); i > 0 {
		h.env = m[i]
	}
	if i := re.SubexpIndex("service"); i > 0 {
		h.service = m[i]
	}
	return h, true
}

// fields goes through a mapping, and then through those it merges in with "<<", whose
// keys count only where the mapping doesn't have them.
func (s *search) fields(n *yaml.Node, seen map[string]bool, do func(key string, value *yaml.Node) error) error {
	if n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n.Kind == yaml.SequenceNode { // "<<: [*a, *b]"
		for _, m := range n.Content {
			if err := s.fields(m, seen, do); err != nil {
				return err
			}
		}
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return nil
	}
	var merged []*yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		if err := s.look(); err != nil {
			return err
		}
		key, value := n.Content[i], n.Content[i+1]
		switch {
		case key.Tag == "!!merge":
			merged = append(merged, value)
		case key.Kind == yaml.ScalarNode && !seen[key.Value]:
			seen[key.Value] = true
			if err := do(key.Value, value); err != nil {
				return err
			}
		}
	}
	for _, m := range merged {
		if err := s.fields(m, seen, do); err != nil {
			return err
		}
	}
	return nil
}

// parse reads all documents of a file. JSON is YAML, too.
func parse(text string) ([]*yaml.Node, error) {
	var out []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader([]byte(text)))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, doc.Content...)
	}
}

// versionsAt lists the versions that a path leads to in a file. The documents of a file
// are a list, too, for a path that starts with one.
func versionsAt(docs []*yaml.Node, p path) ([]hit, error) {
	s := search{left: maxNodes}
	for _, d := range docs {
		if p[0].key == nil && d.Kind == yaml.MappingNode {
			d = &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{d}}
		}
		if err := s.follow(d, p, hit{}); err != nil {
			return nil, err
		}
	}
	return s.hits, nil
}

// inPaths compares a file before and after its change, if the user's patterns have paths
// for it. A diff alone rarely shows whose tag it is: that is in a line further up. ok is
// false when there is no path for the file, or when it can't be read.
func inPaths(f File, read func(string) ([]byte, error), own *Patterns) (bumps []model.ImageBump, ok bool, err error) {
	patterns := own.of(f.Name, true)
	if len(patterns) == 0 {
		return nil, false, nil
	}
	if !strings.Contains("\n"+f.Diff, "\n+") {
		return nil, true, nil // it sets nothing new
	}
	raw, err := read(f.Name)
	if err != nil {
		return nil, false, &ReadError{err}
	}
	if len(raw) > maxFile {
		return nil, false, fmt.Errorf("larger than %d KiB", maxFile>>10)
	}
	before, err := undo(string(raw), f.Diff)
	if err != nil {
		return nil, false, err
	}
	docs, err := parse(string(raw))
	if err != nil {
		return nil, false, err
	}
	olds, err := parse(before)
	if err != nil {
		return nil, false, fmt.Errorf("before the change: %w", err)
	}
	for _, p := range patterns {
		had, err := versionsAt(olds, p.path)
		if err != nil {
			return nil, false, err
		}
		has, err := versionsAt(docs, p.path)
		if err != nil {
			return nil, false, err
		}
		bumps = append(bumps, p.changes(f.Name, had, has)...)
	}
	return bumps, true, nil
}

// changes pairs the versions that are new with the ones they replace. Their order
// matters only among those that nothing else tells apart.
func (p pattern) changes(file string, had, has []hit) []model.ImageBump {
	left := map[string][]version{}
	for _, h := range had {
		left[h.at] = append(left[h.at], h.version)
	}
	var added []hit
	for _, h := range has {
		if i := slices.Index(left[h.at], h.version); i >= 0 {
			left[h.at] = slices.Delete(left[h.at], i, i+1)
		} else {
			added = append(added, h)
		}
	}
	var out []model.ImageBump
	for _, h := range added {
		b := model.ImageBump{File: file, New: h.String()}
		if old := left[h.at]; len(old) > 0 {
			b.Old, left[h.at] = old[0].String(), old[1:]
		}
		p.place(&b, h.names)
		out = append(out, b)
	}
	return out
}

var hunk = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

var errOtherDiff = errors.New("the file isn't the one that the diff is about")

// undo takes a change back: it returns the file as it was before the diff.
func undo(file, diff string) (string, error) {
	lines := strings.Split(file, "\n")
	var out []string
	at, inside := 0, false
	for line := range strings.SplitSeq(diff, "\n") {
		if m := hunk.FindStringSubmatch(line); m != nil {
			start, err := strconv.Atoi(m[1])
			if err != nil {
				return "", err
			}
			if m[2] != "0" { // without lines, it is the number of the one before
				start--
			}
			if start < at || start > len(lines) {
				return "", errOtherDiff
			}
			out, at, inside = append(out, lines[at:start]...), start, true
			continue
		}
		if !inside || strings.HasPrefix(line, `\`) { // "\ No newline at end of file"
			continue
		}
		switch {
		case line == "":
			// The end of the diff, or an empty line that lost its space.
			if at < len(lines) && lines[at] == "" {
				out, at = append(out, ""), at+1
			}
		case line[0] == '-':
			out = append(out, line[1:])
		case at >= len(lines) || strings.TrimSuffix(lines[at], "\r") != strings.TrimSuffix(line[1:], "\r"):
			return "", errOtherDiff
		default:
			if line[0] == ' ' {
				out = append(out, lines[at])
			}
			at++
		}
	}
	return strings.Join(append(out, lines[at:]...), "\n"), nil
}
