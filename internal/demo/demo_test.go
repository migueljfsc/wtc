package demo

import (
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestEventsValid(t *testing.T) {
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	reqs, exampleSHA := Events(now, 7, "testrun")

	if len(reqs) == 0 {
		t.Fatal("no events generated")
	}
	if len(exampleSHA) < 7 {
		t.Fatalf("exampleSHA %q too short", exampleSHA)
	}

	seenKeys := map[string]bool{}
	// Latest succeeded deploy ts per (service, env) — to prove staging/prod drift.
	latest := map[string]time.Time{}

	for _, r := range reqs {
		// Every request must pass the same validation /ingest/generic applies:
		// this rejects a disallowed source, reserved dedup prefix, or bad enum.
		ev, err := r.ToEvent(now)
		if err != nil {
			t.Fatalf("ToEvent(%q): %v", r.DedupKey, err)
		}
		if seenKeys[r.DedupKey] {
			t.Fatalf("duplicate dedup_key %q — repeat runs would collide", r.DedupKey)
		}
		seenKeys[r.DedupKey] = true

		if ev.TS.After(now) {
			t.Fatalf("event %q is in the future: %s", r.DedupKey, ev.TS)
		}
		if ev.Kind == model.KindDeploy && ev.Status == model.StatusSucceeded {
			k := ev.Service + "/" + ev.Env
			if ev.TS.After(latest[k]) {
				latest[k] = ev.TS
			}
		}
	}

	// The seed must produce real staging↔prod drift for at least one service,
	// so `wtc diff staging prod` is non-trivial in the demo.
	drift := false
	for _, svc := range services {
		s, okS := latest[svc+"/staging"]
		p, okP := latest[svc+"/prod"]
		if okS && (!okP || s.After(p)) {
			drift = true
			break
		}
	}
	if !drift {
		t.Fatal("expected staging to lead prod for some service (diff would be empty)")
	}
}

func TestEventsRunNamespacing(t *testing.T) {
	now := time.Now().UTC()
	a, _ := Events(now, 3, "run-a")
	b, _ := Events(now, 3, "run-b")

	keys := map[string]bool{}
	for _, r := range a {
		keys[r.DedupKey] = true
	}
	for _, r := range b {
		if keys[r.DedupKey] {
			t.Fatalf("dedup_key %q collides across runs — repeat demo runs would overwrite", r.DedupKey)
		}
		if !strings.Contains(r.DedupKey, "run-b") {
			t.Fatalf("dedup_key %q missing run nonce", r.DedupKey)
		}
	}
}

func TestEventsSingleDay(t *testing.T) {
	// days==1: no release is old enough to reach prod; must not panic and must
	// still return a usable example sha.
	reqs, sha := Events(time.Now().UTC(), 1, "one")
	if len(reqs) == 0 || len(sha) < 7 {
		t.Fatalf("days=1 produced %d events, sha %q", len(reqs), sha)
	}
}

// The demo is the first thing people see, so it has to hold one of everything
// the views treat specially.
func TestEventsTellAStory(t *testing.T) {
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	reqs, _ := Events(now, 7, "story")

	var failedDeploy, resolvedAlert bool
	var openAlert, lastProd time.Time
	titles := map[string]bool{}
	for _, r := range reqs {
		ts, err := time.Parse(time.RFC3339, r.TS)
		if err != nil {
			t.Fatal(err)
		}
		switch model.Kind(r.Kind) {
		case model.KindBuild:
			if titles[r.Service+r.Title] {
				t.Errorf("%s: two builds are titled %q", r.Service, r.Title)
			}
			titles[r.Service+r.Title] = true
		case model.KindDeploy:
			if r.Status == string(model.StatusFailed) {
				failedDeploy = true
				if reason, _ := r.Details["message"].(string); reason == "" {
					t.Errorf("%s doesn't say why it failed", r.Title)
				}
			}
			if r.Service == "api" && r.Env == "prod" && ts.After(lastProd) {
				lastProd = ts
			}
		case model.KindAlert:
			if r.Status == string(model.StatusSucceeded) {
				resolvedAlert = r.DurationMS != nil
			} else {
				openAlert = ts
			}
		}
	}
	if !failedDeploy {
		t.Error("no failed deploy")
	}
	if !resolvedAlert {
		t.Error("no resolved alert that says how long it lasted")
	}
	if d := openAlert.Sub(lastProd); d <= 0 || d > time.Hour {
		t.Errorf("the open alert fires %s after api's last prod deploy, want within the hour", d)
	}
}

func TestEventsNeverInTheFuture(t *testing.T) {
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	for days := 1; days <= 45; days++ {
		reqs, _ := Events(now, days, "future")
		for _, r := range reqs {
			if ts, err := time.Parse(time.RFC3339, r.TS); err != nil || ts.After(now) {
				t.Errorf("--days %d: %q at %s", days, r.Title, r.TS)
			}
		}
	}
}

// The live demo plays these for as long as the page is open.
func TestLive(t *testing.T) {
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	seeded, _ := Events(now, 7, "live")
	titles := map[string]bool{}
	for _, r := range seeded {
		titles[r.Title] = true
	}

	rows := map[string]string{} // dedup key → last status
	refs := map[string]map[string]bool{}
	for step := range 5 * LiveSteps {
		r := Live(now.Add(time.Duration(step)*time.Second), "live", step)
		ev, err := r.ToEvent(now)
		if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		if ev.Kind == model.KindMerge && titles[r.Title] {
			t.Errorf("step %d: %q is not a new change", step, r.Title)
		}
		titles[r.Title] = true
		if first := step%LiveSteps == 0; first != (ev.Kind == model.KindMerge) {
			t.Errorf("step %d is a %s", step, ev.Kind)
		}
		if ev.Kind == model.KindMerge {
			continue // over at once
		}
		was, seen := rows[r.DedupKey]
		if started := r.Status == string(model.StatusStarted); started == seen || (seen && was != string(model.StatusStarted)) {
			t.Errorf("step %d: %q goes from %q to %q", step, r.Title, was, r.Status)
		}
		rows[r.DedupKey] = r.Status
		if refs[r.Ref] == nil {
			refs[r.Ref] = map[string]bool{}
		}
		refs[r.Ref][r.Env] = true
	}
	if len(refs) != 5 {
		t.Errorf("%d changes in 5 rounds", len(refs))
	}
	for ref, envs := range refs {
		for _, env := range []string{"", "dev", "staging", "prod"} {
			if !envs[env] {
				t.Errorf("change %s never got to %q", ref[:7], env)
			}
		}
	}
}

func TestEveryServiceHasAnOwner(t *testing.T) {
	reqs, _ := Events(time.Now(), 7, "owners")
	for _, r := range reqs {
		if r.Service != "" && Owner(r.Service, r.Repo) == "" {
			t.Errorf("%s has no owner", r.Service)
		}
	}
}
