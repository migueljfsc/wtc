package normalize

import "testing"

func TestCommitInATag(t *testing.T) {
	r, err := NewTagResolver(nil)
	if err != nil {
		t.Fatal(err)
	}
	const full = "46b93c870014ed9ee43488f0463b0f0744ac327c"
	tests := []struct {
		tag  string
		want string
	}{
		{"sha-abc1234", "abc1234"}, // docker/metadata-action
		{"sha-" + full, full},
		{"abc1234", "abc1234"},
		{full, full},
		{"1.4.2-abc1234", "abc1234"},
		{"v1.4.2-abc1234", "abc1234"},
		{"102-be64072", "be64072"},             // number of the run
		{"main-abc1234", "abc1234"},            // branch
		{"main-abc1234-1700000000", "abc1234"}, // as the Flux docs suggest for image automation
		{"main-abc1234-20261226153000", "abc1234"},
		{"20261226.1530-abc1234", "abc1234"},
		{"feat-login_abc1234", "abc1234"},
		{"feat-defaced-abc1234", "abc1234"}, // the last one counts
		{"v1.4.2-14-g2414721", "2414721"},   // git describe
		{"v1.4.2-14-gabc1234-dirty", "abc1234"},
		{"abc1234-amd64", "abc1234"},
		{"ghcr.io/acme/api:102-be64072", "be64072"},
		{"localhost:5000/acme/api:1.4.2-abc1234", "abc1234"},

		// One in 27 short shas has no letters.
		{"102-1234567", "1234567"},
		{"sha-1234567", "1234567"},
		{"sha-20261226", "20261226"},
		{"abc1234-7654321", "abc1234"},

		{"latest", ""},
		{"1.4.2", ""},
		{"1.4.2-20261226", ""},
		{"main-20261226-1700000000", ""},
		{"17012345678", ""}, // the id of a run
		{"sha-xyz9999", ""},
		{"1.4.2-rc.1", ""},
		{"abc12", ""},
		{"", ""},
		{"ghcr.io/acme/abc1234-api:1.4.2", ""},
		{"ghcr.io/acme/abc1234", ""},
		{"localhost:5000/abc1234", ""},
		{"api@1.4.2-abc1234", ""}, // the version of a chart, which may be from anywhere
	}
	for _, tt := range tests {
		if got := r.Resolve(tt.tag); got != tt.want {
			t.Errorf("Resolve(%q) = %q, want %q", tt.tag, got, tt.want)
		}
	}
}

// Patterns go first, and what they don't match is up to the built-in rules.
func TestTagPatterns(t *testing.T) {
	r, err := NewTagResolver([]string{`^build(?P<sha>[0-9a-f]{7,40})of[0-9a-f]+$`, `^(?P<sha>[0-9a-f]{7})-[0-9a-f]{7}$`})
	if err != nil {
		t.Fatal(err)
	}
	for tag, want := range map[string]string{
		"buildabc1234of77": "abc1234", "ghcr.io/acme/api:buildabc1234of77": "abc1234",
		"abc1234-def5678": "abc1234", "sha-abc1234": "abc1234",
	} {
		if got := r.Resolve(tag); got != want {
			t.Errorf("Resolve(%q) = %q, want %q", tag, got, want)
		}
	}

	if _, err := NewTagResolver([]string{`^broken(`}); err == nil {
		t.Error("invalid regex must error")
	}
	if _, err := NewTagResolver([]string{`^no-group$`}); err == nil {
		t.Error("missing sha group must error")
	}
}

func TestResolveIgnoresTheDigest(t *testing.T) {
	r, err := NewTagResolver(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"sha-abc1234@sha256:0a1b2c3d4e5f", "localhost:5000/api:sha-abc1234@sha256:0a1b2c3d4e5f", "1.4.0-abc1234@sha256:0a1b2c3d4e5f"} {
		if got := r.Resolve(tag); got != "abc1234" {
			t.Errorf("%s leads to %q", tag, got)
		}
	}
	if got := r.Resolve("ghcr.io/acme/api@sha256:0a1b2c3d4e5f"); got != "" {
		t.Errorf("a digest leads to %q", got)
	}
}
