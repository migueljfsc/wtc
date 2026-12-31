package enrich

import "strings"

// Pushed is what a webhook says about the commits of a push, oldest first.
type Pushed struct {
	Before  string // what the branch was at, only zeros if it is new
	Commits []string
}

// OtherBranch reports whether a branch is known not to be the default one.
func OtherBranch(ref, defaultBranch string) bool {
	return defaultBranch != "" && strings.TrimPrefix(ref, "refs/heads/") != defaultBranch
}

// Parents are the commits before the one at i. A webhook doesn't name them, but it lists
// them in order. The last one can be a merge, which comes after what was there before and
// brings the others.
func (p Pushed) Parents(i int) []string {
	var out []string
	if (i == 0 || i == len(p.Commits)-1) && strings.Trim(p.Before, "0") != "" {
		out = append(out, p.Before)
	}
	if i > 0 {
		out = append(out, p.Commits[i-1])
	}
	return out
}

// TagIn returns the name of the git tag in a ref, "" for a branch.
func TagIn(ref string) string {
	tag, ok := strings.CutPrefix(ref, "refs/tags/")
	if !ok {
		return ""
	}
	return tag
}
