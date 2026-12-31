package normalize

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// TagResolver finds the git commit in an image tag, the join that `wtc where` relies
// on. It knows the usual ways to put one there (commitIn), and tag_patterns adds others.
type TagResolver struct {
	patterns []*regexp.Regexp
	releases *Releases // nil when no git tags are known
}

// NewTagResolver compiles patterns. Each must contain a group named `sha`; errors
// surface at startup.
func NewTagResolver(patterns []string) (*TagResolver, error) {
	r := &TagResolver{}
	for i, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("tag_patterns[%d]: %w", i, err)
		}
		if re.SubexpIndex("sha") < 0 {
			return nil, fmt.Errorf("tag_patterns[%d]: missing (?P<sha>...) capture group", i)
		}
		r.patterns = append(r.patterns, re)
	}
	return r, nil
}

// Resolve returns the commit in a tag, or in the tag of an image, and "" when there is
// none. The patterns go first, in their order. A digest behind the tag doesn't matter.
func (r *TagResolver) Resolve(image string) string {
	image, _, _ = strings.Cut(image, "@sha256:")
	tag := tagOf(image)
	for _, s := range []string{image, tag} {
		for _, re := range r.patterns {
			if m := re.FindStringSubmatch(s); m != nil {
				return m[re.SubexpIndex("sha")]
			}
		}
	}
	return commitIn(tag)
}

// tagOf returns the tag of an image, or what it is given if that is only a tag. The
// version of a chart ("api@1.4.2") is none.
func tagOf(image string) string {
	name := image[strings.LastIndex(image, "/")+1:]
	if _, tag, ok := strings.Cut(name, ":"); ok {
		return tag
	}
	if name != image || strings.Contains(name, "@") {
		return ""
	}
	return name
}

var (
	shaPart = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	number  = regexp.MustCompile(`^[0-9]+$`)
)

// commitIn finds a commit that is a part of the tag by itself, as in sha-abc1234,
// 1.4.2-abc1234, 102-abc1234, main-abc1234-1700000000 or 1.4.2-14-gabc1234. The last one
// counts, since a branch in front of it can look like one.
func commitIn(tag string) string {
	parts := strings.FieldsFunc(tag, func(c rune) bool { return strings.ContainsRune("-_.", c) })
	var sha, digits string
	for i, p := range parts {
		if i > 0 && parts[i-1] == "sha" && shaPart.MatchString(p) {
			return p
		}
		if i > 0 && number.MatchString(parts[i-1]) { // git describe
			if after, ok := strings.CutPrefix(p, "g"); ok && shaPart.MatchString(after) {
				return after
			}
		}
		switch {
		case !shaPart.MatchString(p):
		case !number.MatchString(p):
			sha = p
		case !isOtherNumber(p):
			digits = p
		}
	}
	return cmp.Or(sha, digits)
}

// isOtherNumber tells dates, timestamps and the ids of CI runs from a short sha without
// any letters, which one in 27 is.
func isOtherNumber(p string) bool {
	if len(p) > 8 {
		return true
	}
	day, err := time.Parse("20060102", p)
	return err == nil && day.Year() >= 1990 && day.Year() < 2100
}
