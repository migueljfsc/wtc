package query

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// The things Overdue looks for.
const (
	CheckNotDeployed = "not_deployed" // merged, never deployed
	CheckNotFinished = "not_finished" // started, never finished
	CheckNotFetched  = "not_fetched"  // a source that Flux can't fetch
	CheckNotUpdated  = "not_updated"  // image tags that Flux can't commit
	CheckBlocked     = "blocked"      // Flux objects that wait for a dependency
	CheckStopped     = "stopped"      // a Flux object that doesn't reconcile any more
	CheckWaiting     = "waiting"      // in one environment, not in the next
	CheckQuiet       = "quiet"        // a source that stopped reporting
)

// OverdueChecks lists the checks in the order they are shown.
var OverdueChecks = []string{CheckNotDeployed, CheckNotFinished, CheckNotFetched, CheckNotUpdated, CheckBlocked, CheckStopped, CheckWaiting, CheckQuiet}

// OverdueTitle is a check's heading.
func OverdueTitle(check string) string {
	switch check {
	case CheckNotDeployed:
		return "Merged, never deployed"
	case CheckNotFinished:
		return "Started, never finished"
	case CheckNotFetched:
		return "Can't be fetched"
	case CheckNotUpdated:
		return "Can't update image tags"
	case CheckBlocked:
		return "Held up by a dependency"
	case CheckStopped:
		return "Stopped reconciling"
	case CheckWaiting:
		return "Waiting longer than usual"
	default:
		return "Gone quiet"
	}
}

const (
	overdueWindow = 30 * 24 * time.Hour // the past that things are compared with
	overdueCases  = 20                  // at most this many past cases...
	overdueFewest = 5                   // ...and at least this many to know what is usual

	lateFloor     = 15 * time.Minute // never late sooner than this
	lateUnknown   = time.Hour        // late when nothing is known about the usual
	waitFloor     = 24 * time.Hour
	waitUnknown   = 7 * 24 * time.Hour
	quietFloor    = time.Hour
	quietEvents   = 20                 // a source with fewer isn't judged
	quietSpan     = 7 * 24 * time.Hour // nor one seen for less than a week, weekend included
	stoppedFloor  = time.Hour          // and three intervals, for something that reports each time it runs
	arrivalLeeway = time.Minute        // clocks of the code host and the cluster differ
)

// OverdueInput is what the ledger doesn't know.
type OverdueInput struct {
	Now      time.Time
	EnvOrder []string // promotion order; empty = well-known names
	Previews model.Previews
	Ignore   *OverdueIgnores
	Heard    map[Stream]time.Time // latest delivery per source, stored or not
	Polled   []PollHealth         // sources that a poller reads
	Scope    store.AggScope       // services and owners
}

// Stream is one source in one cluster, which can go quiet by itself.
type Stream struct{ Source, Cluster string }

func (s Stream) String() string {
	if s.Cluster == "" {
		return s.Source
	}
	return fmt.Sprintf("%s (%s)", s.Source, s.Cluster)
}

// PollHealth says how a poller is doing.
type PollHealth struct {
	Source       string
	Every        time.Duration
	FailingSince time.Time // zero = it works
	Repos        []string  // the ones that fail
	Error        string    // why the first of them does
}

// OverdueReport lists what should have happened by now.
type OverdueReport struct {
	AsOf  time.Time     `json:"as_of"`
	Items []OverdueItem `json:"items"`
}

// OverdueItem is one thing that didn't happen, as far as wtc has heard. Subject,
// What and Detail say it in words: "api", "sha-6118df8 to prod", "merged 2 h ago".
type OverdueItem struct {
	Key     string `json:"key"` // the same for as long as this is overdue
	Check   string `json:"check"`
	Subject string `json:"subject"`
	What    string `json:"what"`
	Detail  string `json:"detail"`
	Note    string `json:"note,omitempty"`
	Reason  string `json:"reason,omitempty"` // the error, which can name what not everybody should see

	Since   time.Time `json:"since"`
	Due     time.Time `json:"due"` // when it became overdue
	Service string    `json:"service,omitempty"`
	Env     string    `json:"env,omitempty"`      // where it is missing
	From    string    `json:"from_env,omitempty"` // for waiting: where it is
	Source  string    `json:"source,omitempty"`
	Cluster string    `json:"cluster,omitempty"`
	Repo    string    `json:"repo,omitempty"`
	Owner   string    `json:"owner,omitempty"`
	Ref     string    `json:"ref,omitempty"` // a commit to look it up by
	URL     string    `json:"url,omitempty"`
	Object  string    `json:"object,omitempty"` // what stopped, fails or waits, such as Kustomization/shop/api, if that is why

	Objects []string      `json:"objects,omitempty"` // instead of Object, if they are several
	Places  []model.Place `json:"places,omitempty"`  // instead of Service and Owner, if theirs differ
}

// Everywhere lists the places that it is about.
func (i OverdueItem) Everywhere() []model.Place {
	if len(i.Places) > 0 {
		return i.Places
	}
	return []model.Place{{Env: i.Env, Cluster: i.Cluster, Service: i.Service, Owner: i.Owner}}
}

// OverdueIgnore leaves out the items that match all of its fields, with the globs
// notifications use.
type OverdueIgnore struct {
	Check   string `yaml:"check" json:"check,omitempty"`
	Env     string `yaml:"env" json:"env,omitempty"`
	Service string `yaml:"service" json:"service,omitempty"`
	Repo    string `yaml:"repo" json:"repo,omitempty"`
	Owner   string `yaml:"owner" json:"owner,omitempty"`
	Source  string `yaml:"source" json:"source,omitempty"`
	Cluster string `yaml:"cluster" json:"cluster,omitempty"`
}

// fields pairs each pattern with what it is compared to.
func (g OverdueIgnore) fields(i OverdueItem) [][2]string {
	return [][2]string{
		{g.Check, i.Check}, {g.Env, i.Env}, {g.Service, i.Service}, {g.Repo, i.Repo},
		{g.Owner, i.Owner}, {g.Source, i.Source}, {g.Cluster, i.Cluster},
	}
}

// OverdueIgnores is a compiled list. nil ignores nothing.
type OverdueIgnores struct {
	rules []OverdueIgnore
	globs map[string]*regexp.Regexp
}

// CompileOverdueIgnore checks the patterns, so a bad one fails at startup.
func CompileOverdueIgnore(rules []OverdueIgnore) (*OverdueIgnores, error) {
	c := &OverdueIgnores{rules: rules, globs: map[string]*regexp.Regexp{}}
	for i, r := range rules {
		if r == (OverdueIgnore{}) {
			return nil, fmt.Errorf("ignore[%d] is empty and would hide everything", i)
		}
		if r.Check != "" && !slices.Contains(OverdueChecks, r.Check) {
			return nil, fmt.Errorf("ignore[%d]: unknown check %q (want one of %s)", i, r.Check, strings.Join(OverdueChecks, ", "))
		}
		for _, f := range r.fields(OverdueItem{}) {
			if f[0] == "" {
				continue
			}
			re, err := normalize.CompileGlob(f[0])
			if err != nil {
				return nil, fmt.Errorf("ignore[%d]: %w", i, err)
			}
			c.globs[f[0]] = re
		}
	}
	return c, nil
}

func (c *OverdueIgnores) match(i OverdueItem) bool {
	return c != nil && slices.ContainsFunc(c.rules, func(r OverdueIgnore) bool {
		return !slices.ContainsFunc(r.fields(i), func(f [2]string) bool {
			return f[0] != "" && !c.globs[f[0]].MatchString(f[1])
		})
	})
}

// Overdue finds what should have happened by now and didn't, going by how long the
// same thing took before. It can only say what wtc has heard: a lost webhook looks
// like a deploy that never came.
func Overdue(ctx context.Context, st *store.Store, tags *normalize.TagResolver, in OverdueInput) (*OverdueReport, error) {
	events, err := st.HistoryInWindow(ctx, in.Now.Add(-overdueWindow), in.Now, nil)
	if err != nil {
		return nil, err
	}
	o := overdue{
		in: in, tags: tags, events: events,
		deploys: map[place][]model.Event{}, removed: map[place]time.Time{}, made: map[string]time.Time{},
		quiet: map[Stream]bool{}, halted: map[place]OverdueItem{}, coming: map[place]bool{},
	}
	if o.img, err = imagesAmong(ctx, st, events, in.Now); err != nil {
		return nil, err
	}
	o.from = newOrigins(tags, o.img)
	o.index()
	if err := o.stillThere(ctx, st); err != nil {
		return nil, err
	}
	if o.goneEnvs, err = st.Emptied(ctx, "env", in.Now); err != nil {
		return nil, err
	}
	if o.goneClusters, err = st.Emptied(ctx, "cluster", in.Now); err != nil {
		return nil, err
	}

	quiet := o.goneQuiet() // first: the others mention it
	stopped, err := o.stopped(ctx, st)
	if err != nil {
		return nil, err
	}
	failing, err := o.failing(ctx, st)
	if err != nil {
		return nil, err
	}
	blocked, err := o.blocked(ctx, st, stopped)
	if err != nil {
		return nil, err
	}
	missing, err := o.notDeployed(ctx, st)
	if err != nil {
		return nil, err
	}
	items := slices.Concat(missing, o.notFinished(), failing, blocked, stopped)
	waiting, err := o.waiting(ctx, st)
	if err != nil {
		return nil, err
	}
	items = slices.Concat(items, waiting, quiet)

	items = slices.DeleteFunc(items, o.leftOut)
	slices.SortStableFunc(items, func(a, b OverdueItem) int {
		return cmp.Or(
			cmp.Compare(slices.Index(OverdueChecks, a.Check), slices.Index(OverdueChecks, b.Check)),
			a.Due.Compare(b.Due), cmp.Compare(a.Key, b.Key),
		)
	})
	return &OverdueReport{AsOf: in.Now, Items: append([]OverdueItem{}, items...)}, nil
}

// leftOut reports whether an item is ignored or not asked for.
func (o *overdue) leftOut(i OverdueItem) bool {
	return o.in.Ignore.match(i) || !slices.ContainsFunc(i.Everywhere(), func(p model.Place) bool {
		return anyIn(o.in.Scope.Services, []string{p.Service}) && anyIn(o.in.Scope.Owners, []string{p.Owner})
	})
}

// place is where a service runs.
type place struct{ service, env string }

type overdue struct {
	in     OverdueInput
	tags   *normalize.TagResolver
	events []model.Event // of the window, oldest first

	deploys map[place][]model.Event // oldest first, whatever their outcome
	removed map[place]time.Time     // services that no longer run there
	// Everything was removed from these, and when.
	goneEnvs, goneClusters map[string]time.Time

	img    *images
	from   *origins
	made   map[string]time.Time // short app commit → when it was merged or built
	quiet  map[Stream]bool
	halted map[place]OverdueItem // why nothing new gets there: what stopped, waits or can't be fetched
	coming map[place]bool        // a merged promotion hasn't arrived
}

func (o *overdue) index() {
	for _, e := range o.events {
		switch e.Kind {
		case model.KindDeploy, model.KindRollback:
			if e.Service != "" && o.lasting(e.Env) {
				p := place{e.Service, e.Env}
				o.deploys[p] = append(o.deploys[p], e)
			}
		case model.KindRemoval:
			if e.Status == model.StatusSucceeded {
				for _, p := range e.Everywhere() {
					o.removed[place{p.Service, p.Env}] = e.TS
				}
			}
		case model.KindMerge, model.KindPush, model.KindBuild:
			if o.from.learn(e) {
				continue
			}
			if _, known := o.made[short(e.Ref)]; !known && e.Ref != "" {
				o.made[short(e.Ref)] = e.TS
			}
		}
	}
}

// stillThere forgets the removals of a mere part of a service, and those that were
// undone.
func (o *overdue) stillThere(ctx context.Context, st *store.Store) error {
	envs := set{}
	for p := range o.removed {
		envs.add(p.env)
	}
	latest, err := st.LatestSucceededDeploys(ctx, envs.sorted(), o.in.Now, store.AggScope{})
	for _, d := range latest {
		delete(o.removed, place{d.Service, d.Env})
	}
	return err
}

func (o *overdue) lasting(env string) bool { return env != "" && !o.in.Previews.Match(env) }

// version identifies what a deploy brought, comparable between environments. "" =
// it can't be told.
func (o *overdue) version(d model.Event) string {
	if sha := o.from.app(d); sha != "" {
		return short(sha)
	}
	if tag := o.img.tag(d); tag != "" {
		return tag
	}
	if d.Artifact != "" && (chart(d) == "" || !o.img.sets(d.Service)) {
		return versionOf(d)
	}
	return ""
}

// late says when something becomes overdue, from how long it took before (oldest
// first), and what is usual: 0 when there are too few cases to tell.
func late(took []time.Duration, floor, unknown time.Duration) (after, usual time.Duration) {
	took = took[max(0, len(took)-overdueCases):]
	if len(took) < overdueFewest {
		return unknown, 0
	}
	secs := make([]float64, len(took))
	for i, d := range took {
		secs[i] = d.Seconds()
	}
	slices.Sort(secs)
	usual = time.Duration(percentile(secs, 0.9) * float64(time.Second)).Round(time.Second)
	return max(floor, 2*usual), usual
}

func (o *overdue) ago(t time.Time) string { return model.Span(o.in.Now.Sub(t)) }

// notDeployed finds promotions that were merged and never reached their environment.
func (o *overdue) notDeployed(ctx context.Context, st *store.Store) ([]OverdueItem, error) {
	reporting := set{} // environments that wtc hears deploys from
	deployed := set{}
	for p := range o.deploys {
		reporting.add(p.env)
		deployed.add(p.service)
	}
	bumps := map[place][]model.Event{}
	for _, merged := range o.events {
		if merged.Kind.Deploys() {
			continue
		}
		for _, e := range byPlace(merged) {
			if reporting[e.Env] && deployed[e.Service] && len(bumpedTags(e.Payload)) > 0 {
				p := place{e.Service, e.Env}
				bumps[p] = append(bumps[p], e)
			}
		}
	}

	var out []OverdueItem
	for p, merged := range bumps {
		var took []time.Duration
		for _, m := range merged[:len(merged)-1] {
			if at, ok := o.arrival(p, m); ok && at.After(m.TS) {
				took = append(took, at.Sub(m.TS))
			}
		}
		last := merged[len(merged)-1] // the ones before it no longer matter
		if _, ok := o.arrival(p, last); ok || o.removed[p].After(last.TS) || o.goneEnvs[p.env].After(last.TS) {
			continue
		}
		if ok, err := o.changedNothing(ctx, st, p, last); err != nil {
			return nil, err
		} else if ok {
			continue
		}
		o.coming[p] = true
		after, usual := late(took, lateFloor, lateUnknown)
		if o.in.Now.Sub(last.TS) <= after {
			continue
		}
		change := changeFrom(last, false)
		what := "commit " + change.Number
		switch {
		case strings.HasPrefix(change.Number, "#"):
			what = "PR " + change.Number
		case strings.HasPrefix(change.Number, "!"):
			what = "MR " + change.Number
		}
		if last.Actor != "" {
			what += " by " + last.Actor
		}
		i := o.item(CheckNotDeployed, last, last.TS, after)
		// What is missing is a word from whoever reports the deploys there.
		i.Source, i.Cluster = "", ""
		if ds := o.deploys[p]; len(ds) > 0 {
			i.Source, i.Cluster = string(ds[len(ds)-1].Source), ds[len(ds)-1].Cluster
		}
		i.What = fmt.Sprintf("%s to %s", bumpedTags(last.Payload)[0], p.env)
		verb := "merged"
		if last.Kind == model.KindPush {
			verb = "pushed"
		}
		i.Detail = fmt.Sprintf("%s, %s %s ago", what, verb, o.ago(last.TS))
		if usual > 0 {
			i.Detail += "; usually there within " + model.Span(usual)
		}
		o.excuse(&i, p)
		out = append(out, i)
	}
	return out, nil
}

// changedNothing reports whether a merged promotion, or a later commit of its repo, was
// applied in its environment without changing the service.
func (o *overdue) changedNothing(ctx context.Context, st *store.Store, p place, m model.Event) (bool, error) {
	reconciles, _, err := st.ListEvents(ctx, store.Filter{
		Kinds: []string{string(model.KindReconcile)}, Services: []string{p.service}, Envs: []string{p.env},
		Since: m.TS.Add(-arrivalLeeway), Until: o.in.Now, Limit: skippedMax,
	})
	return slices.ContainsFunc(reconciles, func(r model.Event) bool {
		return r.Status == model.StatusSucceeded && len(changedObjects(r)) == 0 && (refsMatch(r.Ref, m.Ref) || slices.ContainsFunc(o.events, func(c model.Event) bool {
			return (c.Kind == model.KindMerge || c.Kind == model.KindPush) && c.Repo == m.Repo && c.TS.After(m.TS) && refsMatch(c.Ref, r.Ref)
		}))
	}), err
}

// arrival is when a merged promotion showed up in its environment: as itself, as
// anything other than what ran there before, or as something that can't be told.
func (o *overdue) arrival(p place, m model.Event) (time.Time, bool) {
	tags := bumpedTags(m.Payload)
	carries := func(d model.Event) bool { return carries(o.tags, d, m.Ref, tags) }
	var before *model.Event
	for i := range o.deploys[p] {
		d := &o.deploys[p][i] // no copy: there are many of them
		if d.TS.Before(m.TS.Add(-arrivalLeeway)) {
			if d.Status == model.StatusSucceeded {
				before = d
			}
			continue
		}
		if d.Kind == model.KindRollback && !carries(*d) {
			if d.Status == model.StatusSucceeded {
				before = d // it is still to come
			}
			continue
		}
		if carries(*d) || before == nil || !sameVersion(*d, *before) || commitUnknown(*d) {
			return d.TS, true
		}
	}
	if before != nil && carries(*before) {
		return before.TS, true // it was there already
	}
	return time.Time{}, false
}

// notFinished finds builds, deploys, infrastructure runs and migrations that never said
// how they ended.
func (o *overdue) notFinished() []OverdueItem {
	type run struct {
		kind                        model.Kind
		service, env, cluster, repo string
		workflow                    string
	}
	open, took := map[run]model.Event{}, map[run][]time.Duration{}
	tried := map[run]time.Time{} // of what failed again and again, the last time
	for _, e := range o.events {
		switch e.Kind {
		case model.KindBuild, model.KindDeploy, model.KindRollback, model.KindInfraChange, model.KindSchemaChange:
		default:
			continue
		}
		if e.Env != "" && !o.lasting(e.Env) {
			continue
		}
		r := run{e.Kind, e.Service, e.Env, e.Cluster, e.Repo, ""}
		if e.Kind == model.KindBuild {
			r.workflow = workflowName(e.Title)
		}
		if e.Status == model.StatusStarted {
			open[r] = e
			continue
		}
		delete(open, r) // a later run of the same thing ended
		if last := e.Attempts().Last; last.After(tried[r]) {
			tried[r] = last
		}
		if e.DurationMS != nil {
			took[r] = append(took[r], time.Duration(*e.DurationMS)*time.Millisecond)
		}
	}

	var out []OverdueItem
	for r, e := range open {
		after, usual := late(took[r], lateFloor, lateUnknown)
		if o.in.Now.Sub(e.TS) <= after || tried[r].After(e.TS) {
			continue
		}
		i := o.item(CheckNotFinished, e, e.TS, after)
		switch {
		case e.Kind == model.KindDeploy && e.Env != "":
			i.What = "deploy to " + e.Env
		case e.Kind == model.KindRollback && e.Env != "":
			i.What = "rollback in " + e.Env
		case r.workflow != "":
			i.What = r.workflow + " build"
		default:
			i.What = firstLine(e.Title)
		}
		i.Detail = fmt.Sprintf("started %s ago", o.ago(e.TS))
		if usual > 0 {
			i.Detail += "; usually takes up to " + model.Span(usual)
		}
		if s := (Stream{string(e.Source), e.Cluster}); o.quiet[s] {
			i.Note = quietNote(s)
		}
		out = append(out, i)
	}
	return out
}

// stopped finds the Kustomizations that don't report any more, although the others in their
// cluster do. Flux tells nobody when one is suspended, nor when it is deleted after that.
func (o *overdue) stopped(ctx context.Context, st *store.Store) ([]OverdueItem, error) {
	all, err := st.Reconcilers(ctx)
	if err != nil {
		return nil, err
	}
	heard := map[string]time.Time{} // by cluster
	for _, r := range all {
		if r.Heard.After(heard[r.Cluster]) {
			heard[r.Cluster] = r.Heard
		}
	}
	var out []OverdueItem
	for _, r := range all {
		after := stoppedFloor + 3*r.Every
		if heard[r.Cluster].Sub(r.Expected) <= after || o.in.Now.Sub(r.Heard) > overdueWindow {
			continue
		}
		last, err := st.LatestByKey(ctx, r.Key(), o.in.Now)
		if err != nil {
			return nil, err
		}
		if last == nil || last.Env != "" && !o.lasting(last.Env) {
			continue
		}
		p := place{last.Service, last.Env}
		if o.removed[p].After(r.Heard) || o.goneEnvs[p.env].After(r.Heard) || o.goneClusters[r.Cluster].After(r.Heard) {
			continue
		}
		i := o.item(CheckStopped, *last, r.Heard, after)
		i.Key = strings.Join([]string{CheckStopped, r.Cluster, r.Object, model.FormatTS(r.Heard)}, "|")
		i.Due, i.Object = r.Expected.Add(after), r.Object
		i.What = i.at(spokenObject(r.Object))
		i.Detail = fmt.Sprintf("last heard of %s ago, runs every %s", o.ago(r.Heard), model.Span(r.Every))
		i.Note = "it may be suspended or deleted, which Flux doesn't report"
		o.halted[p] = i
		out = append(out, i)
	}
	return out, nil
}

// waiting finds versions that sit in one environment for longer than it usually
// takes them to reach the next.
func (o *overdue) waiting(ctx context.Context, st *store.Store) ([]OverdueItem, error) {
	envs := set{}
	for p := range o.deploys {
		envs.add(p.env)
	}
	order := Stages(envs.sorted(), o.in.EnvOrder)
	if len(order) < 2 {
		return nil, nil
	}
	latest, err := st.LatestSucceededDeploys(ctx, order, time.Time{}, store.AggScope{})
	if err != nil {
		return nil, err
	}
	now := map[place]model.Event{}
	services := set{}
	for _, d := range latest {
		if d.Service != "" {
			services.add(d.Service)
			now[place{d.Service, d.Env}] = d
		}
	}

	var out []OverdueItem
	for _, svc := range services.sorted() {
		var prev string // the environment before this one that the service runs in
		for _, env := range order {
			if _, runs := now[place{svc, env}]; !runs {
				continue
			}
			if prev != "" {
				if i, ok := o.waitingIn(place{svc, prev}, place{svc, env}, now); ok {
					out = append(out, i)
				}
			}
			prev = env
		}
	}
	return out, nil
}

func (o *overdue) waitingIn(here, next place, now map[place]model.Event) (OverdueItem, bool) {
	d, there := now[here], now[next]
	version := o.version
	if version(d) == version(there) && otherChart(d, there) {
		version = versionOf // the image is there, but not the chart
	}
	v, w := version(d), version(there)
	if v == "" || w == "" || v == w || o.coming[next] {
		return OverdueItem{}, false
	}
	if a, b := o.made[v], o.made[w]; !a.IsZero() && b.After(a) && !o.from.line.lacks(v, w) {
		return OverdueItem{}, false // the next one is ahead, as far as anyone knows
	}
	for _, e := range o.deploys[next] {
		if o.from.line.within(v, version(e)) {
			return OverdueItem{}, false // it was there, or it was tried
		}
	}

	since := d.TS
	for _, e := range slices.Backward(o.deploys[here]) {
		if e.Status != model.StatusSucceeded {
			continue
		}
		if version(e) != v {
			break
		}
		since = e.TS
	}
	after, usual := late(o.promotions(here, next, version), waitFloor, waitUnknown)
	if o.in.Now.Sub(since) <= after {
		return OverdueItem{}, false
	}
	i := o.item(CheckWaiting, d, since, after)
	i.Env, i.From = next.env, here.env
	i.Key += "|" + next.env
	name := v
	if tag := o.img.tag(d); chart(d) != "" && tag != "" && v != versionOf(d) {
		name = tag
	} else if d.Artifact != "" {
		name = versionOf(d)
	}
	i.What = fmt.Sprintf("%s in %s, not in %s", name, here.env, next.env)
	i.Detail = "for " + o.ago(since)
	if usual > 0 {
		i.Detail += fmt.Sprintf("; usually in %s within %s", next.env, model.Span(usual))
	}
	o.excuse(&i, next)
	return i, true
}

// promotions says how long versions took from one environment to the next, by themselves or
// in a later one.
func (o *overdue) promotions(here, next place, version func(model.Event) string) []time.Duration {
	var took []time.Duration
	seen := set{}
	for _, e := range o.deploys[here] {
		v := version(e)
		if v == "" || seen[v] || !worked(e) {
			continue
		}
		seen.add(v)
		i := slices.IndexFunc(o.deploys[next], func(d model.Event) bool { return worked(d) && o.from.line.within(v, version(d)) })
		if i >= 0 && o.deploys[next][i].TS.After(e.TS) {
			took = append(took, o.deploys[next][i].TS.Sub(e.TS))
		}
	}
	return took
}

// goneQuiet finds sources that have been silent for longer than they ever were, and
// pollers that fail.
func (o *overdue) goneQuiet() []OverdueItem {
	polled := set{}
	var out []OverdueItem
	for _, p := range o.in.Polled {
		polled.add(p.Source)
		after := max(lateFloor, 3*p.Every)
		if p.FailingSince.IsZero() || o.in.Now.Sub(p.FailingSince) <= after {
			continue
		}
		i := o.item(CheckQuiet, model.Event{Source: model.Source(p.Source)}, p.FailingSince, after)
		i.What = "poller"
		i.Detail = "failing for " + o.ago(p.FailingSince)
		if n := len(p.Repos); n == 1 {
			i.Detail += ", for " + p.Repos[0]
		} else if n > 1 {
			i.Detail += fmt.Sprintf(", for %s and %d more", p.Repos[0], n-1)
		}
		i.Detail += "; wtc doctor says why"
		out = append(out, i)
	}

	type history struct {
		first   time.Time
		last    model.Event
		longest time.Duration
		events  int
	}
	streams := map[Stream]*history{}
	for _, e := range o.events {
		switch e.Source {
		case model.SourceManual, model.SourceAlertmanager:
			continue // people come and go, and no alerts is good news
		}
		if e.Env != "" && !o.lasting(e.Env) || polled[string(e.Source)] {
			continue
		}
		s := Stream{string(e.Source), e.Cluster}
		h := streams[s]
		if h == nil {
			h = &history{first: e.TS, last: e}
			streams[s] = h
		}
		h.longest = max(h.longest, e.TS.Sub(h.last.TS))
		h.last = e
		h.events++
	}
	for s, h := range streams {
		if h.events < quietEvents || h.last.TS.Sub(h.first) < quietSpan || !o.goneClusters[s.Cluster].IsZero() {
			continue
		}
		heard := h.last.TS
		if t := o.in.Heard[s]; t.After(heard) {
			heard = t
		}
		after := max(quietFloor, h.longest*3/2)
		if o.in.Now.Sub(heard) <= after {
			continue
		}
		o.quiet[s] = true
		i := o.item(CheckQuiet, model.Event{Source: h.last.Source, Cluster: s.Cluster, Env: h.last.Env}, heard, after)
		i.What = cmp.Or(s.Cluster, "no events")
		i.Detail = fmt.Sprintf("last heard %s ago; never over %s in the last 30 days", o.ago(heard), model.Span(h.longest))
		out = append(out, i)
	}
	return out
}

// excuse says why nothing may have arrived in a place: what deploys there is silent itself,
// or the source that would report it.
func (o *overdue) excuse(i *OverdueItem, p place) {
	if h, ok := o.halted[p]; ok {
		i.Object = h.Object
		what, ago := spokenObject(h.Object), o.ago(h.Since)
		switch h.Check {
		case CheckNotFetched:
			i.Note = fmt.Sprintf("Flux has not been able to fetch %s for %s", what, ago)
		case CheckBlocked:
			i.Note = fmt.Sprintf("%s has been waiting for a dependency for %s", what, ago)
		default:
			i.Note = fmt.Sprintf("%s was last heard of %s ago, so it may be suspended", what, ago)
		}
		return
	}
	ds := o.deploys[p]
	if len(ds) == 0 {
		return
	}
	d := ds[len(ds)-1]
	if s := (Stream{string(d.Source), d.Cluster}); o.quiet[s] {
		i.Note = quietNote(s)
	}
}

// spokenObject writes an object such as Kustomization/shop/api for people.
func spokenObject(object string) string { return strings.Replace(object, "/", " ", 1) }

func quietNote(s Stream) string {
	return fmt.Sprintf("%s has gone quiet too, so wtc may just not have heard", s)
}

// item starts an item off from the event it is about.
func (o *overdue) item(check string, e model.Event, since time.Time, after time.Duration) OverdueItem {
	i := OverdueItem{
		Check: check, Since: since, Due: since.Add(after),
		Subject: cmp.Or(e.Service, e.Repo, string(e.Source)),
		Service: e.Service, Env: e.Env, Source: string(e.Source), Cluster: e.Cluster,
		Repo: e.Repo, Owner: e.Owner, URL: e.URL,
		Ref: cmp.Or(o.from.app(e), e.Ref),
	}
	if i.Owner == "" {
		if ds := o.deploys[place{e.Service, e.Env}]; len(ds) > 0 {
			i.Owner = ds[len(ds)-1].Owner
		}
	}
	if check == CheckQuiet {
		i.Subject = i.Source
	}
	i.Key = strings.Join([]string{check, i.Subject, e.Env, e.Cluster, cmp.Or(e.DedupKey, model.FormatTS(since))}, "|")
	return i
}

// wellKnownStages order environments when the config doesn't. The portal has the
// same list, in ui/src/lib/envOrder.ts.
var wellKnownStages = []string{
	"dev", "development", "test", "tst", "testing", "qa", "int", "integration",
	"stage", "staging", "stg", "preprod", "pre-prod", "uat", "acc", "acceptance", "canary",
	"prod", "production", "prd", "live",
}

// Stages sorts the environments that have a place in the promotion order, and leaves out
// the others.
func Stages(envs, order []string) []string {
	envs = slices.DeleteFunc(slices.Clone(envs), func(env string) bool { return stageOfEnv(env, order) < 0 })
	slices.SortFunc(envs, byStage(order))
	return envs
}

// production are the names of environments that changes head to, the clearest first.
var production = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^prod(uction)?$`),
	regexp.MustCompile(`(?i)^(prod|prd$|live$)`), // prod-eu
}

// Target is the environment that changes head to: the last one of a configured order, else
// production by its name, else the last known stage. It is "" if that can't be told.
func Target(envs, order []string) string {
	last := func(envs []string) string {
		if len(envs) == 0 {
			return ""
		}
		return envs[len(envs)-1]
	}
	stages := Stages(envs, order)
	if len(envs) == 1 || len(order) > 0 && len(stages) > 0 {
		return cmp.Or(last(stages), last(envs))
	}
	envs = slices.SortedFunc(slices.Values(envs), byStage(order))
	for _, name := range production {
		if named := slices.DeleteFunc(slices.Clone(envs), func(env string) bool { return !name.MatchString(env) }); len(named) > 0 {
			return last(named)
		}
	}
	return last(stages)
}

// LastStep is the promotion that changes take last, such as from staging to prod. Both are
// "" if that can't be told.
func LastStep(envs, order []string) (from, to string) {
	to = Target(envs, order)
	before := Stages(envs, order)
	if i := slices.Index(before, to); i >= 0 {
		before = before[:i]
	}
	if to == "" || len(before) == 0 {
		return "", ""
	}
	return before[len(before)-1], to
}

// byStage compares envs by their place in the promotion order. Those without one
// come last, by name.
func byStage(order []string) func(a, b string) int {
	return func(a, b string) int {
		x, y := stageOfEnv(a, order), stageOfEnv(b, order)
		if x < 0 || y < 0 {
			return cmp.Or(cmp.Compare(min(y, 0), min(x, 0)), cmp.Compare(a, b))
		}
		return cmp.Compare(x, y)
	}
}

// stageOfEnv is an env's place in the promotion order, or -1.
func stageOfEnv(env string, order []string) int {
	if len(order) == 0 {
		order = wellKnownStages
	}
	return slices.IndexFunc(order, func(s string) bool { return strings.EqualFold(s, env) })
}

// Headline sums the report up.
func (r *OverdueReport) Headline() string {
	switch n := len(r.Items); n {
	case 0:
		return "Nothing is overdue."
	case 1:
		return "1 thing is overdue"
	default:
		return fmt.Sprintf("%d things are overdue", n)
	}
}
