package enrich

import (
	"regexp"
	"strings"
)

// The built-in ways to write an image version, all in YAML: kustomize's newTag and
// digest, Helm's tag and digest, and the image of a manifest.
var (
	tagLine    = regexp.MustCompile(`^["']?(?:newTag|tag)["']?:\s*` + value)
	digestLine = regexp.MustCompile(`^["']?digest["']?:\s*` + value)
	imageLine  = regexp.MustCompile(`^["']?image["']?:\s*` + value)
	nameLine   = regexp.MustCompile(`^["']?(name|newName|repository)["']?:\s*` + value)
)

var (
	validTag    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	validDigest = regexp.MustCompile(`^sha\d+:[0-9a-f]{32,}$`)
)

// shortDigest is how many digits of a digest are kept, as Docker shows them.
const shortDigest = 12

// version is what an image is pinned to, by tag, digest or both.
type version struct{ tag, digest string }

func (v version) String() string {
	digest := v.digest
	if algo, sum, ok := strings.Cut(digest, ":"); ok {
		digest = algo + ":" + sum[:min(len(sum), shortDigest)]
	}
	if v.tag != "" && digest != "" {
		return v.tag + "@" + digest
	}
	return v.tag + digest
}

// parseVersion reads a tag, a digest, both, or a whole image with either. The name is
// "" for the first three.
func parseVersion(s string) (name string, v version) {
	if validDigest.MatchString(s) {
		return "", version{digest: s}
	}
	s, digest, _ := strings.Cut(s, "@")
	if validDigest.MatchString(digest) {
		v.digest = digest
	}
	tag := s
	if dir, base := s[:strings.LastIndex(s, "/")+1], s[strings.LastIndex(s, "/")+1:]; dir != "" || strings.Contains(base, ":") {
		base, tag, _ = strings.Cut(base, ":")
		name = dir + base
	}
	if validTag.MatchString(tag) {
		v.tag = tag
	}
	return name, v
}

// found is one image version in one side of a diff.
type found struct {
	version
	changed bool // by the diff, as opposed to being there for context
	// named is the image a version belongs to, for those that count only if it is the
	// service's: manifests name databases and sidecars, too.
	named *string
	// The pattern of the user's that matched, and what it says about the place.
	own   *pattern
	names names
}

// mapping is a YAML mapping that the scan is in.
type mapping struct {
	image string // what the version is of
	last  *found // the version that a tag or a digest can still join
}

// Bumps finds the image versions that a file's diff adds, paired in order with the ones
// it removes. own are the user's patterns for lines, tried before the built-in ones.
func Bumps(f File, own *Patterns) []ImageBump {
	patterns := own.of(f.Name, false)
	if f.Diff == "" || !isYAML(f.Name) && len(patterns) == 0 {
		return nil
	}
	lines := strings.Split(f.Diff, "\n")
	olds, news := scan(lines, '-', isYAML(f.Name), patterns), scan(lines, '+', isYAML(f.Name), patterns)
	left := map[names][]*found{}
	for _, o := range olds {
		left[o.names] = append(left[o.names], o)
	}
	var bumps []ImageBump
	for _, n := range news {
		b := ImageBump{File: f.Name, New: n.String()}
		if same := left[n.names]; len(same) > 0 {
			b.Old, left[n.names] = same[0].String(), same[1:]
		}
		if n.named != nil {
			if *n.named == "" {
				continue // can't be told whose it is
			}
			b.Image = *n.named
		}
		if n.own != nil {
			n.own.place(&b, n.names)
		}
		bumps = append(bumps, b)
	}
	return bumps
}

// scan reads one side of a diff, the lines marked with sign and those that didn't
// change, and returns the versions that differ from the other side.
func scan(lines []string, sign byte, yaml bool, own []pattern) []*found {
	var all []*found
	open := map[int]*mapping{} // by indentation of the keys
	for _, line := range lines {
		if strings.HasPrefix(line, "@@") || strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			clear(open)
			continue
		}
		if len(line) < 2 || line[0] != sign && line[0] != ' ' {
			continue
		}
		changed := line[0] == sign
		text := strings.TrimLeft(line[1:], " \t")
		if text == "" || text[0] == '#' {
			continue
		}
		start := len(line) - 1 - len(text)
		at, item := start, false
		for strings.HasPrefix(text, "- ") {
			rest := strings.TrimLeft(text[1:], " ")
			at, text, item = at+len(text)-len(rest), rest, true
		}
		for k := range open {
			if k > at || item && k > start {
				delete(open, k)
			}
		}
		in := open[at]
		if in == nil {
			in = &mapping{}
			open[at] = in
		}
		add := func(v version, named *string) *found {
			if v == (version{}) {
				return nil
			}
			f := &found{version: v, changed: changed, named: named}
			all = append(all, f)
			return f
		}

		if p, v, at := ownVersion(text, own); p != nil {
			f := add(v, nil)
			f.own, f.names = p, at
			continue
		}
		if !yaml {
			continue
		}
		if m := tagLine.FindStringSubmatch(text); m != nil {
			_, v := parseVersion(m[1])
			if f := in.last; f != nil && f.tag == "" && v.digest == "" && v.tag != "" {
				f.tag = v.tag
				if changed {
					f.changed, f.named = true, nil
				}
				continue
			}
			in.last = add(v, nil)
		} else if m := digestLine.FindStringSubmatch(text); m != nil {
			_, v := parseVersion(m[1])
			if v.digest == "" {
				continue
			}
			if f := in.last; f != nil && f.digest == "" {
				f.digest = v.digest
				if changed && !f.changed {
					f.changed, f.named = true, &in.image
				}
				continue
			}
			in.last = add(version{digest: v.digest}, &in.image)
		} else if m := imageLine.FindStringSubmatch(text); m != nil {
			if name, v := parseVersion(m[1]); name != "" {
				add(v, &name)
			}
		} else if m := nameLine.FindStringSubmatch(text); m != nil && (m[1] != "name" || in.image == "") {
			in.image = m[2]
		}
	}
	out := all[:0]
	for _, f := range all {
		if f.changed {
			out = append(out, f)
		}
	}
	return out
}

// ownVersion finds a version with the first of the user's patterns that matches a line.
func ownVersion(text string, own []pattern) (*pattern, version, names) {
	for i := range own {
		p := &own[i]
		m := p.line.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		group := func(n int) string {
			if n < 0 {
				return ""
			}
			return m[n]
		}
		if _, v := parseVersion(m[p.tag]); v != (version{}) {
			return p, v, names{group(p.env), group(p.service)}
		}
		break
	}
	return nil, version{}, names{}
}

// fits reports whether an image looks like the one of a service, which often has the
// name of its repo: shop-api for api, payments for payments-service.
func fits(image, service, repo string) bool {
	base := func(s string) string { return strings.ToLower(s[strings.LastIndex(s, "/")+1:]) }
	name, svc := words(base(image)), words(strings.ToLower(service))
	return name != "" && (strings.Contains(name, svc) || strings.HasPrefix(svc, name) || name == words(base(repo)))
}

// words writes a name as "-shop-api-", so that parts are compared as a whole.
func words(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '_' || r == '.' })
	if len(parts) == 0 {
		return ""
	}
	return "-" + strings.Join(parts, "-") + "-"
}
