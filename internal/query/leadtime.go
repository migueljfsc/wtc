package query

import (
	"math"
	"sort"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// LeadTimeGroup is the lead time to one environment: how long changes took to
// reach it, from a change first entering the pipeline (its earliest
// build/merge/push) to its first succeeded deploy there. Median and p90 are in
// seconds; both absent when no change reached the env in the window.
//
// This is pipeline lead time (build/merge → deploy) — the DORA "lead time for
// changes" derived from the artifacts wtc already stores, via the same tag↔sha
// join `where` performs. It is not literal first-commit→deploy: the commit's
// authored time arrives only with compare-API enrichment. It is windowed like
// the rest of DORA, so it is most accurate over a window at least as long as
// the promotion cycle (a build outside the window can't anchor the start).
type LeadTimeGroup struct {
	Env           string   `json:"env"`
	Samples       int      `json:"samples"`
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	P90Seconds    *float64 `json:"p90_seconds,omitempty"`
}

type ltAccum struct {
	startTS  time.Time            // earliest intent (build/merge/push) ts
	deployTS map[string]time.Time // env → earliest succeeded deploy ts
	services set
	owners   set
}

// leadTime groups the window's build/merge/push/deploy events by the app commit
// sha they carry, joined like Changesets, and derives per env the median and p90
// of the intent→deploy durations.
func leadTime(evs []model.Event, tags *normalize.TagResolver, img *images, scope store.AggScope) []LeadTimeGroup {
	groups := map[string]*ltAccum{}
	joinChanges(evs, tags, img, func(key, _ string, e model.Event) {
		g := groups[key]
		if e.Kind.Deploys() {
			// A sha that never entered the pipeline in-window can't be timed, and going
			// back to one says nothing about how long it took.
			if g == nil || e.Status != model.StatusSucceeded || e.WasThere() || e.Kind == model.KindRollback {
				return
			}
			if cur, ok := g.deployTS[e.Env]; !ok || e.TS.Before(cur) {
				g.deployTS[e.Env] = e.TS
			}
		} else {
			if g == nil {
				g = &ltAccum{startTS: e.TS, deployTS: map[string]time.Time{}, services: set{}, owners: set{}}
				groups[key] = g
			}
			if e.TS.Before(g.startTS) {
				g.startTS = e.TS
			}
		}
		g.services.add(e.Service)
		g.owners.add(e.Owner)
	})

	// Per-env samples = deploy − start, with a change-level scope filter (a
	// change counts if it touched a scoped service and is owned by a scoped
	// team); env is filtered per sample.
	samples := map[string][]float64{}
	for _, g := range groups {
		if !anyIn(scope.Services, g.services.sorted()) || !anyIn(scope.Owners, g.owners.sorted()) {
			continue
		}
		for env, dts := range g.deployTS {
			if env == "" || !anyIn(scope.Envs, []string{env}) {
				continue
			}
			if dts.Before(g.startTS) { // clock skew / out-of-order: no negative lead time
				continue
			}
			samples[env] = append(samples[env], dts.Sub(g.startTS).Seconds())
		}
	}

	out := make([]LeadTimeGroup, 0, len(samples))
	for env, xs := range samples {
		sort.Float64s(xs)
		med, p90 := percentile(xs, 0.5), percentile(xs, 0.9)
		out = append(out, LeadTimeGroup{Env: env, Samples: len(xs), MedianSeconds: &med, P90Seconds: &p90})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Env < out[j].Env })
	return out
}

// percentile returns the p-quantile (p in [0,1]) of an ascending-sorted slice,
// linearly interpolating between adjacent ranks. Empty → 0.
func percentile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}
	rank := p * float64(n-1)
	lo, hi := int(math.Floor(rank)), int(math.Ceil(rank))
	if lo == hi {
		return sorted[lo]
	}
	frac := rank - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}
