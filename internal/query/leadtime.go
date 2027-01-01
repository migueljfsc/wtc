package query

import (
	"math"
	"slices"
	"sort"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// LeadTimeGroup is the lead time to one environment: how long changes took to
// reach it, from a change first entering the pipeline (its earliest
// build/merge/push) to its first succeeded deploy there. Median and p90 are in
// seconds; both absent when no change reached the env in the window.
//
// Where images are deployed, only the changes that take one count. A change of manifests is
// there minutes after its merge, and there are often more of those.
//
// This is pipeline lead time (build/merge → deploy) — the DORA "lead time for
// changes" derived from the artifacts wtc already stores, via the same tag↔sha
// join `where` performs. It is not literal first-commit→deploy: the commit's
// authored time arrives only with compare-API enrichment. The deploys are those of the
// window, and a change can be older.
type LeadTimeGroup struct {
	Env           string   `json:"env"`
	Samples       int      `json:"samples"`
	Applied       int      `json:"applied"` // changes of manifests, left out
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	P90Seconds    *float64 `json:"p90_seconds,omitempty"`
}

type ltAccum struct {
	startTS  time.Time       // earliest intent (build/merge/push) ts
	deploys  map[string]stop // env → earliest succeeded deploy
	services set
	owners   set
}

// leadTime derives per env the median and p90 of how long the changes that arrived took.
func leadTime(j *journey, scope store.AggScope) []LeadTimeGroup {
	groups := map[string]*ltAccum{}
	type place struct{ env, service string }
	before := map[place][]ran{}
	for _, d := range j.before {
		before[place{d.Env, d.Service}] = append(before[place{d.Env, d.Service}], j.ran(d))
	}
	wasThere := func(d model.Event, sha string) bool {
		return slices.ContainsFunc(before[place{d.Env, d.Service}], func(r ran) bool { has, _ := j.has(r, sha); return has })
	}
	j.tell(func(s stop) {
		g, e := groups[s.key], s.event
		if e.Kind.Deploys() {
			// A change of which only deploys are known can't be timed, and going back to one
			// says nothing about how long it took.
			if g == nil || s.unsure || e.Status != model.StatusSucceeded || e.WasThere() || e.Kind == model.KindRollback || wasThere(e, s.key) {
				return
			}
			if cur, ok := g.deploys[e.Env]; !ok || e.TS.Before(cur.event.TS) {
				g.deploys[e.Env] = s
			}
		} else {
			if g == nil {
				g = &ltAccum{startTS: e.TS, deploys: map[string]stop{}, services: set{}, owners: set{}}
				groups[s.key] = g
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
	applied := map[string]int{}
	images := set{} // envs that they are deployed to
	for _, d := range slices.Concat(j.before, j.deploys) {
		if scope.Match(d.Env, d.Cluster, d.Service, d.Owner) && j.from.app(d) != "" {
			images.add(d.Env)
		}
	}
	for _, g := range groups {
		if !anyIn(scope.Services, g.services.sorted()) || !anyIn(scope.Owners, g.owners.sorted()) {
			continue
		}
		for env, s := range g.deploys {
			if env == "" || !anyIn(scope.Envs, []string{env}) {
				continue
			}
			if s.event.TS.Before(g.startTS) { // clock skew / out-of-order: no negative lead time
				continue
			}
			if images[env] && s.applied {
				applied[env]++
				continue
			}
			samples[env] = append(samples[env], s.event.TS.Sub(g.startTS).Seconds())
		}
	}

	envs := set{}
	for env := range samples {
		envs.add(env)
	}
	for env := range applied {
		envs.add(env)
	}
	out := make([]LeadTimeGroup, 0, len(envs))
	for env := range envs {
		g := LeadTimeGroup{Env: env, Samples: len(samples[env]), Applied: applied[env]}
		if xs := samples[env]; len(xs) > 0 {
			sort.Float64s(xs)
			med, p90 := percentile(xs, 0.5), percentile(xs, 0.9)
			g.MedianSeconds, g.P90Seconds = &med, &p90
		}
		out = append(out, g)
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
