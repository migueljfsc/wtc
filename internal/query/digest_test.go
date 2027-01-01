package query

import (
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

func TestSameTag(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, c := range []struct {
		x, y string
		want bool
	}{
		{"1.4.0", "ghcr.io/acme/api:1.4.0", true},
		{"1.4.0", "1.4.1", false},
		{"1.4.0@sha256:aaaaaaaaaaaa", "ghcr.io/acme/api:1.4.0@sha256:" + a, true},
		{"1.4.0@sha256:aaaaaaaaaaaa", "ghcr.io/acme/api:1.4.0", true}, // one doesn't say
		{"main@sha256:aaaaaaaaaaaa", "main@sha256:bbbbbbbbbbbb", false},
		{"main@sha256:aaaaaaaaaaaa", "localhost:5000/api:main@sha256:" + b, false},
		{"sha256:aaaaaaaaaaaa", "ghcr.io/acme/api@sha256:" + a, true},
		{"sha256:aaaaaaaaaaaa", "1.4.0", false},
		{"", "", false},
		{"ghcr.io/acme/api", "ghcr.io/acme/web", false},
	} {
		if sameTag(c.x, c.y) != c.want || sameTag(c.y, c.x) != c.want {
			t.Errorf("%q and %q: want %v", c.x, c.y, c.want)
		}
	}
}

// Manifests from an OCI registry whose commit isn't known: what the digest says counts,
// and not the tag that an environment follows, nor how its Kustomization is called.
func TestDiffOfManifestsByDigest(t *testing.T) {
	x, y := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, tt := range []struct {
		staging, prod string
		same          bool
	}{
		{"api@staging@sha256:" + x, "api@production@sha256:" + x, true},
		{"api-staging@latest@sha256:" + x, "api-prod@latest@sha256:" + x, true},
		{"api@sha256:" + x, "api@production@sha256:" + x, true},
		{"api@latest@sha256:" + x, "api@latest@sha256:" + y, false},
	} {
		o := overlays{newHistory(t)}
		named := func(artifact string) func(*model.Event) {
			return func(e *model.Event) { e.Artifact, e.Ref = artifact, "" }
		}
		o.deploy("api", "staging", "x", 8, named(tt.staging))
		o.deploy("api", "prod", "y", 7, named(tt.prod))
		r, err := Diff(t.Context(), o.st, o.resolver(), "staging", "prod", time.Time{}, store.AggScope{})
		if err != nil || len(r.Rows) != 1 {
			t.Fatalf("%+v, %v", r, err)
		}
		if d := r.Rows[0]; d.InSync != tt.same || d.Basis != BasisManifests {
			t.Errorf("%s and %s: %+v", tt.staging, tt.prod, d)
		}
		a, b := r.Rows[0].Versions()
		if len(a) > 45 || len(b) > 45 || !tt.same && a == b {
			t.Errorf("shown as %s and %s", a, b)
		}
	}
}

func TestPromotionWithADigestArrives(t *testing.T) {
	o := overlays{newHistory(t)}
	o.deploy("api", "prod", "ccc0000", 200)
	o.promoteAll("aaa1111", "api", "prod", 190, "api/prod=x>1.4.0@sha256:aaaaaaaaaaaa")
	expect(t, o.overdue(), "not_deployed api")
	o.deploy("api", "prod", "ccc0001", 189, func(e *model.Event) { e.Artifact = "ghcr.io/acme/api:1.4.0@sha256:" + strings.Repeat("a", 64) })
	expect(t, o.overdue())
	if r := o.pending(store.AggScope{}); len(r.Services) != 0 {
		t.Errorf("%+v", r.Services)
	}
}
