package query

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// HandoffInput asks what whoever takes over should know.
type HandoffInput struct {
	Since, Now time.Time
	Scope      store.AggScope
	EnvOrder   []string // promotion order; empty = well-known names
	Previews   model.Previews
	Migrations *normalize.MigrationFiles // nil knows the usual ones
	Overdue    []OverdueItem             // everywhere, as Overdue finds it for the services and owners in Scope
}

// HandoffReport is what happened since a moment, and what is still the case however long
// ago it happened: alerts that fire, deploys that failed, versions that somebody went back
// to, and what should have happened by now.
type HandoffReport struct {
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`

	Alerts    []HandoffAlert   `json:"alerts"`    // those that fire first
	Failures  []HandoffFailure `json:"failures"`  // of deploys, rollbacks and migrations; the open ones first
	Rollbacks []HandoffDetour  `json:"rollbacks"` // likewise
	Hotfixes  []HandoffDetour  `json:"hotfixes"`  // deployed by hand past the GitOps engine that manages the service, likewise
	Overdue   []OverdueItem    `json:"overdue"`   // all but versions that wait for longer than usual

	Envs     []HandoffEnv `json:"envs"`     // where something was deployed, the one that changes head to first
	Previews EnvStats     `json:"previews"` // deploys to all previews, which count nowhere else

	Others     []model.Event `json:"others"`      // changes by hand, to configs, infrastructure and databases, and removals; newest first
	MoreOthers int           `json:"more_others"` // others is cut at 200

	Unmapped    int      `json:"unmapped"`
	NewServices []string `json:"new_services"` // first ever seen inside the window; none if everything was
}

// EnvStats counts deploys.
type EnvStats struct {
	Total  int `json:"total"`
	Failed int `json:"failed"`
}

func (s *EnvStats) add(deploy model.Event) {
	s.Total++
	if deploy.Status == model.StatusFailed {
		s.Failed++
	}
}

// HandoffAlert is an alert, however often it fired.
type HandoffAlert struct {
	Name     string      `json:"name"`
	Event    model.Event `json:"event"` // the last time
	Firing   bool        `json:"firing"`
	Times    int         `json:"times"`
	LastedMS int64       `json:"lasted_ms"`        // altogether
	Unsure   bool        `json:"unsure,omitempty"` // nobody knows when one of the times ended, so lasted_ms leaves it out
	Cause    *Cause      `json:"cause,omitempty"`
}

// HandoffFailure is a run of failures in one place.
type HandoffFailure struct {
	Event  model.Event  `json:"event"` // the last one
	Reason string       `json:"reason,omitempty"`
	Times  int          `json:"times"`
	Since  time.Time    `json:"since"` // of what was still broken at the beginning, only the latest try before it counts
	Last   time.Time    `json:"last"`
	Fixed  *model.Event `json:"fixed,omitempty"` // what worked there next, or removed it

	// The rollback that it led to, for as long as nothing else is deployed. That version
	// works, but the one that somebody wanted doesn't.
	RolledBack *model.Event `json:"rolled_back,omitempty"`
}

// HandoffDetour is a deploy or rollback that led away from the latest version.
type HandoffDetour struct {
	Event model.Event  `json:"event"`
	From  string       `json:"from,omitempty"`  // the version that ran before
	Until *model.Event `json:"until,omitempty"` // what replaced it

	// Of a deploy by hand: what usually applies the service, and stopped doing so.
	Stopped *OverdueItem `json:"stopped,omitempty"`
}

// HandoffEnv is what was deployed to an environment.
type HandoffEnv struct {
	Env string `json:"env"`
	EnvStats
	Rollbacks int `json:"rollbacks"`
	// The services that run another version than at the beginning. Left out for the
	// environments that changes only pass through, unless they were asked for by name.
	Changed []HandoffService `json:"changed,omitzero"`
	// What else was deployed: changes that left the version as it was. Newest first, and
	// left out like the above.
	SameVersion []HandoffChange `json:"same_version,omitzero"`

	deploys []model.Event          // those that worked, oldest first
	before  map[string]model.Event // what ran at the beginning, by service
}

// HandoffChange is a change to one or several services.
type HandoffChange struct {
	Services []string    `json:"services"`
	Deploy   model.Event `json:"deploy"` // the last that brought it
}

// HandoffService is a service's step from the version that ran at the beginning.
type HandoffService struct {
	PendingService
	Deploy model.Event `json:"deploy"` // what brought the version that runs now
}

// preview reports whether an env is one of a pull request that nobody asked for by name.
func (in HandoffInput) preview(env string) bool {
	return in.Previews.Match(env) && !slices.Contains(in.Scope.Envs, env)
}

const (
	handoffMaxOthers = 200
	handoffMaxCauses = 5 // each takes a few queries
)

// handoffKinds are the kinds that a handoff is about.
var handoffKinds = []model.Kind{
	model.KindDeploy, model.KindRollback, model.KindRemoval, model.KindAlert, model.KindManual,
	model.KindConfigChange, model.KindInfraChange, model.KindSchemaChange,
}

// Handoff sums up what happened since a moment, for whoever takes over.
func Handoff(ctx context.Context, st *store.Store, tags *normalize.TagResolver, in HandoffInput) (*HandoffReport, error) {
	r := &HandoffReport{Since: in.Since.UTC(), Until: in.Now.UTC(), Others: []model.Event{}, NewServices: []string{}}
	all, err := st.WholeEventsInWindow(ctx, in.Since, time.Time{}, handoffKinds)
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(e model.Event) bool {
		if !within(in.Scope, e) {
			return true
		}
		if in.preview(e.Env) {
			if e.Kind == model.KindDeploy {
				r.Previews.add(e)
			}
			return true
		}
		if e.Env == "" {
			r.Unmapped++
		}
		return false
	})

	ended, err := endedBefore(ctx, st, in)
	if err != nil {
		return nil, err
	}
	for _, e := range all {
		tried := e.Kind.Deploys() || e.Kind == model.KindSchemaChange
		if e.Status == model.StatusSucceeded && (tried || e.Kind == model.KindRemoval) || e.Status.Broken() && tried {
			ended = append(ended, e)
		}
	}
	r.Failures = failuresOf(ended, in.Since)
	r.Rollbacks = detoursOf(ended, in.Since, func(e model.Event) bool { return e.Kind == model.KindRollback })
	r.joinRollbacks()
	r.Hotfixes = detoursOf(ended, in.Since, func(e model.Event) bool { return e.Kind == model.KindDeploy && e.ManagedBy() != "" })

	r.addOverdue(in)

	if err := r.addAlerts(ctx, st, tags, in, all); err != nil {
		return nil, err
	}
	if err := r.addEnvs(ctx, st, tags, in, all); err != nil {
		return nil, err
	}
	if err := r.nameDeploys(ctx, st, tags); err != nil {
		return nil, err
	}
	r.addOthers(all)
	return r, r.addNewServices(ctx, st, in, all)
}

// endedBefore returns, oldest first, what was the case at the beginning, and what was
// tried since although it had failed before.
func endedBefore(ctx context.Context, st *store.Store, in HandoffInput) ([]model.Event, error) {
	out, err := st.Standing(ctx, in.Since)
	if err != nil {
		return nil, err
	}
	retried, err := st.RetriedSince(ctx, in.Since)
	if err != nil {
		return nil, err
	}
	seen := set{}
	out = slices.DeleteFunc(append(out, retried...), func(e model.Event) bool {
		known := seen[e.ID]
		seen.add(e.ID)
		return known || !e.TS.Before(in.Since) || in.preview(e.Env) || !within(in.Scope, e)
	})
	slices.SortStableFunc(out, func(a, b model.Event) int { return cmp.Or(a.TS.Compare(b.TS), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

// addOthers lists what is neither a deploy nor an alert, nor among the failures.
func (r *HandoffReport) addOthers(all []model.Event) {
	for _, e := range slices.Backward(all) {
		if e.Kind.Deploys() || e.Kind == model.KindAlert || e.Kind == model.KindSchemaChange && e.Status.Broken() {
			continue
		}
		if len(r.Others) == handoffMaxOthers {
			r.MoreOthers++
			continue
		}
		r.Others = append(r.Others, *withoutBody(e))
	}
}

// within reports whether one of the places of an event is in scope.
func within(scope store.AggScope, e model.Event) bool {
	return slices.ContainsFunc(e.Everywhere(), func(p model.Place) bool {
		return scope.Match(p.Env, p.Cluster, p.Service, p.Owner)
	})
}

// settles reports whether e decides how things are where f failed: another try, or the
// end of the service. For a migration, only another one is.
func settles(e, f model.Event) bool {
	if e.Kind != model.KindRemoval && e.Kind.Deploys() != f.Kind.Deploys() {
		return false
	}
	return f.Env != "" && store.Follows(e, f)
}

// failuresOf joins the failures in one place that nothing that worked came between. Events
// are oldest first. It leaves out what was repaired before since.
func failuresOf(events []model.Event, since time.Time) []HandoffFailure {
	out := []HandoffFailure{}
	var open []int
	for _, e := range events {
		broken, known := e.Status.Broken(), false
		open = slices.DeleteFunc(open, func(i int) bool {
			f := &out[i]
			if !settles(e, f.Event) || !broken && !e.TS.After(f.Last) { // it was tried again afterwards
				return false
			}
			if !broken {
				f.Fixed = &e
				return true
			}
			f.add(e)
			known = true
			return false
		})
		if broken && !known {
			f := HandoffFailure{Since: e.TS}
			f.add(e)
			open, out = append(open, len(out)), append(out, f)
		}
	}
	return slices.DeleteFunc(out, func(f HandoffFailure) bool { return f.Fixed != nil && f.Fixed.TS.Before(since) })
}

// joinRollbacks makes the rollback that a failure led to a part of it, since that is one
// thing to look at. Then it sorts the failures.
func (r *HandoffReport) joinRollbacks() {
	for i := range r.Failures {
		f := &r.Failures[i]
		r.Rollbacks = slices.DeleteFunc(r.Rollbacks, func(d HandoffDetour) bool {
			if d.Until != nil || !settles(d.Event, f.Event) || f.Fixed != nil && f.Fixed.ID != d.Event.ID {
				return false
			}
			f.RolledBack = &d.Event
			return true
		})
		if f.RolledBack != nil {
			f.Fixed = nil
		}
	}
	slices.SortStableFunc(r.Failures, func(a, b HandoffFailure) int {
		return cmp.Or(openFirst(a.Fixed, b.Fixed), b.Last.Compare(a.Last))
	})
}

// addOverdue lists what should have happened by now. That a version waits for its promotion
// is no trouble. An object that stopped belongs to what it is to blame for: a deploy by hand
// that Flux doesn't undo, or a merge that never arrives.
func (r *HandoffReport) addOverdue(in HandoffInput) {
	r.Overdue = []OverdueItem{}
	blamed := set{}
	for _, i := range in.Overdue {
		if i.Check == CheckWaiting || !anyIn(in.Scope.Envs, []string{i.Env}) || !anyIn(in.Scope.Clusters, []string{i.Cluster}) {
			continue
		}
		if i.Check == CheckStopped {
			d := slices.IndexFunc(r.Hotfixes, func(d HandoffDetour) bool {
				return d.Until == nil && d.Event.ManagedBy() == i.Object && slices.Contains(d.Event.Envs(), i.Env)
			})
			if d >= 0 {
				r.Hotfixes[d].Stopped = &i
			}
			if d >= 0 || blamed[i.Cluster+":"+i.Object] {
				continue
			}
		} else if i.Object != "" {
			blamed.add(i.Cluster + ":" + i.Object)
		}
		r.Overdue = append(r.Overdue, i)
	}
}

// add counts another failure, which can stand for several attempts.
func (f *HandoffFailure) add(e model.Event) {
	f.Event, f.Reason, f.Last = e, Reason(e), e.TS
	a := e.Attempts()
	f.Times += max(1, a.Times)
	if a.Last.After(f.Last) {
		f.Last = a.Last
	}
}

// detoursOf finds the events that led away from the latest version, and what replaced them.
// Events are oldest first. It leaves out what was replaced before since.
func detoursOf(events []model.Event, since time.Time, is func(model.Event) bool) []HandoffDetour {
	out := []HandoffDetour{}
	for i, e := range events {
		if e.Status != model.StatusSucceeded || !is(e) {
			continue
		}
		d := HandoffDetour{Event: e}
		for _, later := range events[i+1:] {
			if later.Status == model.StatusSucceeded && settles(later, e) {
				d.Until = &later
				break
			}
		}
		if d.Until == nil || !d.Until.TS.Before(since) {
			out = append(out, d)
		}
	}
	slices.SortStableFunc(out, func(a, b HandoffDetour) int {
		return cmp.Or(openFirst(a.Until, b.Until), b.Event.TS.Compare(a.Event.TS))
	})
	return out
}

// openFirst sorts what has no end before what has.
func openFirst(a, b *model.Event) int {
	switch {
	case a == nil && b != nil:
		return -1
	case a != nil && b == nil:
		return 1
	}
	return 0
}

// addAlerts sums up the alerts that ended since the beginning, and those that still fire.
func (r *HandoffReport) addAlerts(ctx context.Context, st *store.Store, tags *normalize.TagResolver, in HandoffInput, all []model.Event) error {
	firing, err := st.Firing(ctx)
	if err != nil {
		return err
	}
	type key struct{ name, env, cluster, service string }
	at := map[key]int{}
	r.Alerts = []HandoffAlert{}
	add := func(e model.Event) {
		if in.preview(e.Env) || !within(in.Scope, e) {
			return
		}
		name, _, _ := strings.Cut(firstLine(e.Title), ": ")
		k := key{name, e.Env, e.Cluster, e.Service}
		i, known := at[k]
		if !known {
			i = len(r.Alerts)
			at[k] = i
			r.Alerts = append(r.Alerts, HandoffAlert{Name: name, Event: *withoutBody(e)})
		}
		a := &r.Alerts[i]
		a.Times++
		switch {
		case e.Status != model.StatusSucceeded:
			a.Firing = true
			a.LastedMS += in.Now.Sub(e.TS).Milliseconds()
		case e.DurationMS == nil:
			a.Unsure = true
		default:
			a.LastedMS += *e.DurationMS
		}
	}
	for _, e := range firing {
		add(e)
	}
	for _, e := range slices.Backward(all) {
		if e.Kind == model.KindAlert && e.Status == model.StatusSucceeded {
			add(e)
		}
	}
	for i := range r.Alerts[:min(len(r.Alerts), handoffMaxCauses)] {
		a := &r.Alerts[i]
		if a.Cause, err = AlertCause(ctx, st, tags, a.Event); err != nil {
			return err
		}
	}
	return nil
}

// addEnvs counts the deploys per environment, and says what runs now where changes head to.
func (r *HandoffReport) addEnvs(ctx context.Context, st *store.Store, tags *normalize.TagResolver, in HandoffInput, all []model.Event) error {
	found := map[string]*HandoffEnv{}
	changed := map[string]set{} // services by env
	r.Envs = []HandoffEnv{}
	for _, e := range all {
		if !e.Kind.Deploys() || e.WasThere() {
			continue
		}
		env := found[e.Env]
		if env == nil {
			env = &HandoffEnv{Env: e.Env}
			found[e.Env], changed[e.Env] = env, set{}
		}
		if e.Kind == model.KindRollback {
			env.Rollbacks++
		} else {
			env.add(e)
		}
		if e.Status == model.StatusSucceeded && e.Env != "" && e.Service != "" {
			changed[e.Env].add(e.Service)
			env.deploys = append(env.deploys, e)
		}
	}

	known, err := st.Envs(ctx, time.Time{})
	if err != nil {
		return err
	}
	stages := Stages(known, in.EnvOrder)
	for _, env := range found {
		i := slices.Index(stages, env.Env)
		if i < 0 || i == len(stages)-1 || slices.Contains(in.Scope.Envs, env.Env) {
			if env.Changed, env.before, err = changedSince(ctx, st, tags, in, env.Env, changed[env.Env], all); err != nil {
				return err
			}
		}
		r.Envs = append(r.Envs, *env)
	}
	slices.SortFunc(r.Envs, func(a, b HandoffEnv) int {
		return cmp.Or(headedTo(a, stages)-headedTo(b, stages), cmp.Compare(a.Env, b.Env))
	})
	return nil
}

// headedTo sorts the last stage first, then the environments that are none, and then the
// earlier stages.
func headedTo(e HandoffEnv, stages []string) int {
	switch i := slices.Index(stages, e.Env); i {
	case len(stages) - 1:
		return 0
	case -1:
		return 1
	default:
		return len(stages) - i
	}
}

// changedSince compares what runs in an env with what ran at the beginning, and returns
// that, too.
func changedSince(ctx context.Context, st *store.Store, tags *normalize.TagResolver, in HandoffInput, env string, services set, all []model.Event) ([]HandoffService, map[string]model.Event, error) {
	if len(services) == 0 {
		return []HandoffService{}, nil, nil
	}
	p := pending{
		ctx: ctx, st: st, tags: tags, deployed: set{}, few: true,
		in: PendingInput{From: env, To: env, ChangesOnly: true, Migrations: in.Migrations, Scope: store.AggScope{Owners: in.Scope.Owners}},
	}
	run := func(at time.Time) (map[string]model.Event, error) {
		latest, err := st.LatestSucceededDeploys(ctx, []string{env}, at, store.AggScope{Clusters: in.Scope.Clusters})
		out := map[string]model.Event{}
		for _, d := range latest {
			p.deployed.add(d.Service) // all, because telling services of one repo apart needs them
			if services[d.Service] {
				out[d.Service] = d
			}
		}
		return out, err
	}
	before, err := run(in.Since)
	if err != nil {
		return nil, nil, err
	}
	now, err := run(time.Time{})
	if err != nil {
		return nil, nil, err
	}
	for _, e := range all { // what wtc first heard of since then ran before
		if _, there := before[e.Service]; !there && e.WasThere() && e.Env == env {
			before[e.Service] = e
		}
	}
	var report PendingReport
	if err := p.compare(&report, now, before); err != nil {
		return nil, nil, err
	}
	out := make([]HandoffService, len(report.Services))
	for i, s := range report.Services {
		if s.Current == "" { // there can have been others during the period
			s.Notes = []string{"no version from before this period is known"}
		}
		out[i] = HandoffService{PendingService: s, Deploy: now[s.Service]}
	}
	return out, before, nil
}

// addSameVersion lists what was deployed without a new version, by change. The deploys have
// to have their names. told are the events that the report is about already.
func (env *HandoffEnv) addSameVersion(before map[string]*model.Event, told set) {
	env.SameVersion = []HandoffChange{}
	listed := map[string]set{} // changes by service, which a new version brought
	for _, s := range env.Changed {
		listed[s.Service] = set{}
		for _, c := range s.Changes {
			listed[s.Service].add(c.Number)
		}
	}
	version := func(e *model.Event) string {
		if e == nil || e.Deployed == nil {
			return ""
		}
		return e.Deployed.Version
	}
	ran := map[target]string{}
	at := map[string]int{} // by headline
	for _, d := range env.deploys {
		place := target{d.Env, d.Cluster, d.Service}
		was := cmp.Or(ran[place], version(before[d.Service]))
		ran[place] = version(&d)
		changes, changed := listed[d.Service]
		same := was != "" && ran[place] == was || !changed && manifestsOnly(d)
		if !same || told[d.ID] || d.Deployed != nil && d.Deployed.Number != "" && changes[d.Deployed.Number] {
			continue
		}
		what := d.Headline()
		i, known := at[what]
		if !known {
			i = len(env.SameVersion)
			at[what] = i
			env.SameVersion = append(env.SameVersion, HandoffChange{})
		}
		c := &env.SameVersion[i]
		c.Deploy = *withoutBody(d)
		if !slices.Contains(c.Services, d.Service) {
			c.Services = append(c.Services, d.Service)
			slices.Sort(c.Services)
		}
	}
	slices.SortStableFunc(env.SameVersion, func(a, b HandoffChange) int { return b.Deploy.TS.Compare(a.Deploy.TS) })
}

// nameDeploys says which versions the deploys brought, and which ran before. Nobody needs
// their payloads after that.
func (r *HandoffReport) nameDeploys(ctx context.Context, st *store.Store, tags *normalize.TagResolver) error {
	var named []*model.Event
	for i := range r.Failures {
		named = append(named, &r.Failures[i].Event, r.Failures[i].Fixed, r.Failures[i].RolledBack)
	}
	var deploys []*model.Event
	before := make([]map[string]*model.Event, len(r.Envs))
	for i := range r.Envs {
		env := &r.Envs[i]
		if env.Changed == nil {
			continue
		}
		for n := range env.Changed {
			named = append(named, &env.Changed[n].Deploy)
		}
		for n := range env.deploys {
			deploys = append(deploys, &env.deploys[n])
		}
		before[i] = map[string]*model.Event{}
		for service, e := range env.before {
			before[i][service] = &e
			deploys = append(deploys, &e)
		}
	}
	var away []model.Event
	var detours []*HandoffDetour
	for _, list := range [][]HandoffDetour{r.Rollbacks, r.Hotfixes} {
		for i := range list {
			detours, away = append(detours, &list[i]), append(away, list[i].Event)
			named = append(named, &list[i].Event, list[i].Until)
		}
	}
	ranBefore, err := st.DeploysBefore(ctx, away)
	if err != nil {
		return err
	}
	earlier := make([]*model.Event, len(detours))
	for i, d := range detours {
		if e, ok := ranBefore[d.Event.ID]; ok {
			earlier[i] = &e
		}
	}
	if err := nameEach(ctx, st, tags, slices.Concat(named, earlier, deploys)...); err != nil {
		return err
	}
	for i, d := range detours {
		if e := earlier[i]; e != nil && e.Deployed != nil {
			d.From = e.Deployed.Version
		}
	}
	told := set{}
	for _, e := range named {
		if e != nil {
			*e = *withoutBody(*e)
			told.add(e.ID)
		}
	}
	for i := range r.Envs {
		if r.Envs[i].Changed != nil {
			r.Envs[i].addSameVersion(before[i], told)
		}
	}
	return nil
}

// addNewServices lists the services that wtc heard of for the first time. In its first days
// those are all of them, which is no news.
func (r *HandoffReport) addNewServices(ctx context.Context, st *store.Store, in HandoffInput, all []model.Event) error {
	if watched, err := st.AnyBefore(ctx, in.Since); err != nil || !watched {
		return err
	}
	services, err := st.ServicesFirstSeenSince(ctx, in.Since)
	if err != nil {
		return err
	}
	seen := set{}
	for _, e := range all {
		for _, s := range e.Services() {
			seen.add(s)
		}
	}
	scoped := len(in.Scope.Envs)+len(in.Scope.Clusters)+len(in.Scope.Services)+len(in.Scope.Owners) > 0
	for _, s := range services {
		if !scoped || seen[s] {
			r.NewServices = append(r.NewServices, s)
		}
	}
	return nil
}
