package model

import "slices"

// Previews are the names of environments made for a pull request, as globs: * matches
// anything, ? one character. They come and go, so whatever looks at how things are or
// how well they go leaves them out.
type Previews []string

// DefaultPreviews are the names that most tools and guides use.
var DefaultPreviews = Previews{"pr-*", "mr-*", "preview-*", "review-*", "review/*"}

// Match reports whether env is a preview.
func (p Previews) Match(env string) bool {
	return env != "" && slices.ContainsFunc(p, func(glob string) bool { return globMatch(glob, env) })
}

func globMatch(glob, s string) bool {
	for i := range len(glob) {
		switch {
		case glob[i] == '*':
			for j := range len(s) + 1 {
				if globMatch(glob[i+1:], s[j:]) {
					return true
				}
			}
			return false
		case s == "" || glob[i] != '?' && glob[i] != s[0]:
			return false
		}
		s = s[1:]
	}
	return s == ""
}
