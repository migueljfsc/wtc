package query

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// helmed is what wtc wrap reports of a Helm release: the image that stands for it, or
// its chart, and all of its images.
func helmed(artifact string, images ...string) func(*model.Event) {
	return func(e *model.Event) {
		list, _ := json.Marshal(map[string]any{"artifacts": images})
		e.Source, e.Artifact, e.Payload = model.SourceHelm, artifact, string(list)
	}
}

func TestDiffLooksAtAllImages(t *testing.T) {
	const api = "ghcr.io/acme/api:1.4"
	for name, c := range map[string]struct {
		staging, prod func(*model.Event)
		a, b          string // "" when they are in sync
	}{
		"the same":          {helmed(api, api, "redis:7"), helmed(api, "redis:7", api), "", ""},
		"another image":     {helmed("ghcr.io/acme/api:1.5", "ghcr.io/acme/api:1.5", "redis:8"), helmed(api, api, "redis:7"), "ghcr.io/acme/api:1.5", api},
		"another cache":     {helmed(api, api, "redis:8"), helmed(api, api, "redis:7"), "redis:8", "redis:7"},
		"no name fits":      {helmed("shop@1.0.0", "ghcr.io/acme/web:3", "ghcr.io/acme/jobs:7"), helmed("shop@1.0.0", "ghcr.io/acme/web:2", "ghcr.io/acme/jobs:6"), "web:3, jobs:7", "web:2, jobs:6"},
		"one more":          {helmed(api, api, "redis:7"), helmed(api, api), "redis:7", api},
		"only one is known": {helmed(api, api, "redis:7"), helmed(api), "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHistory(t)
			h.deploy("api", "staging", "", 5, c.staging)
			h.deploy("api", "prod", "", 4, c.prod)
			r, err := Diff(t.Context(), h.st, "staging", "prod", time.Time{}, store.AggScope{})
			if err != nil || len(r.Rows) != 1 {
				t.Fatal(r, err)
			}
			if row := r.Rows[0]; row.InSync != (c.a == "") || c.a != "" && (row.A != c.a || row.B != c.b) {
				t.Errorf("in sync: %v, %q and %q; want %q and %q", row.InSync, row.A, row.B, c.a, c.b)
			}
			p := h.pending(store.AggScope{})
			if waits := len(p.Services) == 1; waits != (c.a != "") {
				t.Errorf("pending: %+v", p)
			} else if waits && (!strings.HasSuffix(c.a, p.Services[0].Next) || !strings.HasSuffix(c.b, p.Services[0].Current)) {
				t.Errorf("%q waits for %q", p.Services[0].Next, p.Services[0].Current)
			}
		})
	}
}

func TestWhereLooksAtAllImages(t *testing.T) {
	h := newHistory(t)
	h.deploy("shop", "prod", "", 5, helmed("shop@1.0.0", "ghcr.io/acme/web:sha-aaa1111", "ghcr.io/acme/jobs:sha-bbb2222"))
	h.deploy("shop", "staging", "", 5, helmed("ghcr.io/acme/web:sha-ccc3333", "ghcr.io/acme/web:sha-ccc3333"))
	for _, sha := range []string{"aaa1111", "bbb2222"} {
		if r, err := Where(t.Context(), h.st, resolver(t), sha, nil); err != nil || len(r.Envs) != 1 || r.Envs[0].Env != "prod" {
			t.Errorf("%s: %+v, %v", sha, r, err)
		}
	}
	h.deploy("shop", "dev", "", 1, helmed("ghcr.io/acme/web:sha-ccc3333", "ghcr.io/acme/web:sha-ccc3333", "ghcr.io/acme/jobs:sha-ddd4444"), byHand)
	if r, err := Where(t.Context(), h.st, resolver(t), "ddd4444", nil); err != nil || len(r.Envs) != 1 {
		t.Errorf("with kubectl: %+v, %v", r, err)
	}
}
