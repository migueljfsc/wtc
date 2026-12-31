package query

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// DefaultDORAWindow is how long after a deploy an alert or rollback is still
// attributed to it for the change-failure rate.
const DefaultDORAWindow = time.Hour

// DORAMetrics is the change-failure rate and MTTR for a scope (overall, an env,
// or an owner). Change-failure rate is a fraction 0..1; MTTR is nil when no
// incident resolved in the window.
type DORAMetrics struct {
	Deploys           int      `json:"deploys"`                // deploys that succeeded or failed
	Unchanged         int      `json:"unchanged"`              // GitOps deploys left out, since the version was there already
	Failures          int      `json:"failures"`               // deploys that failed, caused an alert or were rolled back
	ChangeFailureRate float64  `json:"change_failure_rate"`    // failures / deploys; 0 when no deploys
	Incidents         int      `json:"incidents"`              // resolved alerts counted for MTTR
	MTTRSeconds       *float64 `json:"mttr_seconds,omitempty"` // mean alert firing→resolved; nil when none
}

// DORAGroup is one scope's metrics, keyed by env or owner. The metrics flatten
// into the object (anonymous embedding), so a group is {key, deploys, …}.
type DORAGroup struct {
	Key string `json:"key"`
	DORAMetrics
}

// DORAReport is deploy-quality metrics over a window: overall, per env, and per
// owning team. Deploy frequency lives in the separate deploy-stats endpoint;
// lead time is per env (build/merge → deploy).
type DORAReport struct {
	Since         time.Time       `json:"since"`
	Until         time.Time       `json:"until"`
	WindowSeconds int             `json:"window_seconds"` // failure-attribution window after a deploy
	Env           string          `json:"env"`            // that Overall and ByOwner are about: where changes head to; "" for all
	Overall       DORAMetrics     `json:"overall"`
	ByEnv         []DORAGroup     `json:"by_env"`
	ByOwner       []DORAGroup     `json:"by_owner"`
	LeadTime      []LeadTimeGroup `json:"lead_time"` // build/merge → deploy, per env: median + p90
}

// DORAInput is what DORA is asked about.
type DORAInput struct {
	Since, Until time.Time
	Window       time.Duration // <= 0 for DefaultDORAWindow
	Scope        store.AggScope
	Previews     model.Previews
	EnvOrder     []string
}

type doraAccum struct {
	deploys, unchanged, failures, incidents int
	mttrSum                                 float64 // seconds
}

func (a *doraAccum) metrics() DORAMetrics {
	m := DORAMetrics{Deploys: a.deploys, Unchanged: a.unchanged, Failures: a.failures, Incidents: a.incidents}
	if a.deploys > 0 {
		m.ChangeFailureRate = float64(a.failures) / float64(a.deploys)
	}
	if a.incidents > 0 {
		v := a.mttrSum / float64(a.incidents)
		m.MTTRSeconds = &v
	}
	return m
}

// DORA computes change-failure rate and MTTR over [since, until]. A deployment is a
// deploy that succeeded or failed and, when a GitOps engine reports it, brings a
// version that wasn't there: another image, or another commit when the image isn't
// known. What ran before wtc heard of it is none, and neither is a rollback. It counts as
// a failure if it failed or broke within window, if it is the likeliest cause of an alert in
// the same env within window, or if its service was rolled back or its change reverted there;
// an alert counts from when it began, not from when it resolved. MTTR averages the
// firing→resolved duration of resolved alerts. window <= 0 uses the default. Previews
// don't count unless the scope names them.
func DORA(ctx context.Context, st *store.Store, tags *normalize.TagResolver, in DORAInput) (*DORAReport, error) {
	since, until, window, scope, previews := in.Since, in.Until, in.Window, in.Scope, in.Previews
	if window <= 0 {
		window = DefaultDORAWindow
	}
	// Work in progress says nothing about how well changes ship.
	preview := func(e model.Event) bool { return previews.Match(e.Env) && !slices.Contains(scope.Envs, e.Env) }
	evs, err := st.EventsInWindow(ctx, since, until, []model.Kind{
		model.KindDeploy, model.KindAlert, model.KindRollback, // change failures, time to restore
		model.KindBuild, model.KindMerge, model.KindPush, // lead time
	})
	if err != nil {
		return nil, err
	}

	evs = slices.DeleteFunc(evs, preview)

	// An alert that began in the period but resolved after it is stored under its
	// end time. It still marks the deploy before it as failed.
	later, err := st.EventsInWindow(ctx, until.Add(time.Millisecond), time.Time{}, []model.Kind{model.KindAlert})
	if err != nil {
		return nil, err
	}

	running, img, err := versionsBefore(ctx, st, evs, since, until)
	if err != nil {
		return nil, err
	}

	var deploys, unchanged, alerts []model.Event
	type signal struct {
		ts                    time.Time
		env, cluster, service string
		undoes                bool // the service, so it is about no other
	}
	var signals []signal // alerts, rollbacks and merged reverts, for failure attribution
	for _, e := range evs {
		if !scope.Match(e.Env, e.Cluster, e.Service, e.Owner) {
			continue
		}
		switch e.Kind {
		case model.KindDeploy:
			switch {
			case e.Status != model.StatusSucceeded && e.Status != model.StatusFailed:
			case running.isNew(e, window):
				deploys = append(deploys, e)
			default:
				unchanged = append(unchanged, e)
			}
		case model.KindAlert:
			alerts = append(alerts, e)
			signals = append(signals, signal{e.Began(), e.Env, e.Cluster, e.Service, false})
		case model.KindRollback:
			signals = append(signals, signal{e.TS, e.Env, e.Cluster, e.Service, e.Service != ""})
			running.isNew(e, window) // no deployment, but the next one starts from it
		case model.KindMerge:
			if e.Reverts() {
				for _, p := range e.Everywhere() {
					signals = append(signals, signal{e.TS, p.Env, p.Cluster, p.Service, p.Service != ""})
				}
			}
		}
	}

	for _, e := range later {
		if began := e.Began(); !began.After(until) && !preview(e) && scope.Match(e.Env, e.Cluster, e.Service, e.Owner) {
			signals = append(signals, signal{began, e.Env, e.Cluster, e.Service, false})
		}
	}

	// A deploy is a failure if it failed, if its version stopped working within the
	// window, or if it is the one to blame for a signal: the last in the same env, at most
	// a window before it. A deploy of the service that the signal names comes first, then
	// one on its cluster. An alert can come from another service, and calls its cluster what
	// it likes.
	blamed := set{}
	for _, s := range signals {
		if s.env == "" {
			continue
		}
		culprit, best := "", -1
		for _, d := range slices.Backward(deploys) {
			if d.Env != s.env || !d.TS.Before(s.ts) || s.ts.After(d.TS.Add(window)) {
				continue
			}
			own := s.service != "" && d.Service == s.service
			there := d.Cluster == "" || s.cluster == "" || d.Cluster == s.cluster
			if s.undoes && (!own || !there) {
				continue
			}
			fit := 0
			if own {
				fit += 2
			}
			if there {
				fit++
			}
			if fit > best {
				culprit, best = d.ID, fit
			}
		}
		if culprit != "" {
			blamed.add(culprit)
		}
	}
	isFailure := func(d model.Event) bool {
		return d.Status == model.StatusFailed || running.broke[d.ID] || blamed[d.ID]
	}

	envs := scope.Envs
	if len(envs) == 0 {
		if envs, err = st.Envs(ctx, until); err != nil {
			return nil, err
		}
		envs = slices.DeleteFunc(envs, previews.Match)
	}
	target := Target(envs, in.EnvOrder)
	overall := &doraAccum{}
	byEnv := map[string]*doraAccum{}
	byOwner := map[string]*doraAccum{}
	of := func(m map[string]*doraAccum, k string) *doraAccum {
		if m[k] == nil {
			m[k] = &doraAccum{}
		}
		return m[k]
	}
	// countedIn returns what an event counts for. What happens in the environments before
	// the target says nothing about how it goes there.
	countedIn := func(e model.Event) []*doraAccum {
		var out []*doraAccum
		if e.Env != "" {
			out = append(out, of(byEnv, e.Env))
		}
		if target != "" && e.Env != target {
			return out
		}
		if e.Owner != "" {
			out = append(out, of(byOwner, e.Owner))
		}
		return append(out, overall)
	}

	for _, d := range deploys {
		fail := isFailure(d)
		for _, a := range countedIn(d) {
			a.deploys++
			if fail {
				a.failures++
			}
		}
	}
	for _, d := range unchanged {
		for _, a := range countedIn(d) {
			a.unchanged++
		}
	}
	for _, al := range alerts {
		if al.DurationMS == nil { // it still fires, or nobody knows when it ended
			continue
		}
		for _, a := range countedIn(al) {
			a.incidents++
			a.mttrSum += float64(*al.DurationMS) / 1000
		}
	}

	return &DORAReport{
		Since:         since.UTC(),
		Until:         until.UTC(),
		WindowSeconds: int(window.Seconds()),
		Env:           target,
		Overall:       overall.metrics(),
		ByEnv:         doraGroups(byEnv),
		ByOwner:       doraGroups(byOwner),
		LeadTime:      leadTime(evs, tags, img, scope),
	}, nil
}

// versions tells the deploys that bring a version from the other reports of a GitOps
// engine: it applies commits that change nothing for an app, and says so when an app
// works again.
type versions struct {
	img   *images
	now   map[target]*run
	broke set // ids of deployments whose version stopped working within the window
}

// run is a version for as long as it stays.
type run struct {
	deploy         model.Event // the first of it
	worked, failed bool
}

// isNew takes the succeeded and failed deploys oldest first, and reports whether one
// is a deployment.
func (v *versions) isNew(d model.Event, window time.Duration) bool {
	if !manifestsOnly(d) && !ownCommit(d) {
		return !d.WasThere()
	}
	key := target{d.Env, d.Cluster, d.Service}
	r := v.now[key]
	if r != nil {
		if !v.img.again(d, r.deploy) {
			r = nil
		}
	}
	if r == nil {
		r = &run{deploy: d}
		v.now[key] = r
	}
	if d.Status == model.StatusSucceeded {
		again := r.worked || d.WasThere() // else it is new, or was slow to come up
		r.worked = true
		return !again
	}
	again := r.worked || r.failed
	r.failed = true
	if again && !d.TS.After(r.deploy.TS.Add(window)) {
		v.broke.add(r.deploy.ID)
	}
	return !again
}

// versionsBefore starts from what ran when the period began.
func versionsBefore(ctx context.Context, st *store.Store, evs []model.Event, since, until time.Time) (*versions, *images, error) {
	envs := set{}
	for _, e := range evs {
		if e.Kind.Deploys() && (manifestsOnly(e) || ownCommit(e)) {
			envs.add(e.Env)
		}
	}
	var before []model.Event
	if len(envs) > 0 {
		var err error
		if before, err = st.LatestSucceededPerCluster(ctx, envs.sorted(), since.Add(-time.Millisecond), store.AggScope{}); err != nil {
			return nil, nil, err
		}
	}
	img, err := imagesAmong(ctx, st, slices.Concat(evs, before), until)
	if err != nil {
		return nil, nil, err
	}
	v := &versions{img: img, now: map[target]*run{}, broke: set{}}
	for _, d := range before {
		v.isNew(d, 0)
	}
	return v, img, nil
}

func doraGroups(m map[string]*doraAccum) []DORAGroup {
	out := make([]DORAGroup, 0, len(m))
	for k, a := range m {
		out = append(out, DORAGroup{Key: k, DORAMetrics: a.metrics()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}
