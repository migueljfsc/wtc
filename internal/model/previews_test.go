package model

import "testing"

func TestPreviews(t *testing.T) {
	for _, tt := range []struct {
		globs Previews
		env   string
		want  bool
	}{
		{DefaultPreviews, "pr-12", true},
		{DefaultPreviews, "mr-7", true},
		{DefaultPreviews, "review/cart", true},
		{DefaultPreviews, "review/feature/cart", true},
		{DefaultPreviews, "prod", false},
		{DefaultPreviews, "preprod", false},
		{DefaultPreviews, "preview", false}, // one that lasts
		{DefaultPreviews, "", false},
		{Previews{"feat-*", "p?.tmp"}, "feat-12-cart", true},
		{Previews{"feat-*", "p?.tmp"}, "p1.tmp", true},
		{Previews{"feat-*", "p?.tmp"}, "p12.tmp", false},
		{Previews{"feat-*", "p?.tmp"}, "p1xtmp", false},
		{Previews{"feat-*", "p?.tmp"}, "pr-12", false},
		{Previews{"*"}, "", false}, // no environment is no preview
		{nil, "pr-12", false},
	} {
		if got := tt.globs.Match(tt.env); got != tt.want {
			t.Errorf("%v on %q: %v", tt.globs, tt.env, got)
		}
	}
}
