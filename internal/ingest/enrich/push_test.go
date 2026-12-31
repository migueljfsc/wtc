package enrich

import (
	"slices"
	"testing"
)

func TestOtherBranch(t *testing.T) {
	for _, c := range []struct {
		ref, defaultBranch string
		want               bool
	}{
		{"refs/heads/main", "main", false},
		{"main", "main", false},
		{"refs/heads/fix/login", "main", true},
		{"refs/heads/fix/login", "", false}, // not known
	} {
		if got := OtherBranch(c.ref, c.defaultBranch); got != c.want {
			t.Errorf("%q, where %q is the default: %v", c.ref, c.defaultBranch, got)
		}
	}
}

func TestParentsOfAPush(t *testing.T) {
	const none = "0000000000000000000000000000000000000000"
	for _, c := range []struct {
		before string
		i      int
		want   []string
	}{
		{"aaa", 0, []string{"aaa"}},
		{"aaa", 1, []string{"b1"}},
		{"aaa", 2, []string{"aaa", "b2"}}, // it can be a merge of the others
		{none, 0, nil},
		{none, 2, []string{"b2"}},
	} {
		if got := (Pushed{Before: c.before, Commits: []string{"b1", "b2", "b3"}}).Parents(c.i); !slices.Equal(got, c.want) {
			t.Errorf("commit %d after %s: %q, want %q", c.i, c.before, got, c.want)
		}
	}
}
