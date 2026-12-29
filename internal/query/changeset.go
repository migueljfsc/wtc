package query

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// Changeset collapses every event carrying one app commit sha into a single
// logical change: the build, the merge/push, and the per-env deploys. It is a
// `where` journey summarized for a list view.
type Changeset struct {
	Sha      string    `json:"sha"`      // longest known form of the app commit sha
	Title    string    `json:"title"`    // representative (merge > push of the commit > build > other)
	Services []string  `json:"services"` // distinct services touched
	Envs     []string  `json:"envs"`     // envs with a succeeded deploy of this sha that weren't rolled back since
	Clusters []string  `json:"clusters"` // clusters with a succeeded deploy of this sha
	Owners   []string  `json:"owners"`   // distinct owning teams
	Repos    []string  `json:"repos"`    // distinct source repos
	Actors   []string  `json:"actors"`   // distinct actors
	Kinds    []string  `json:"kinds"`    // distinct kinds present
	Refs     []string  `json:"refs"`     // every ref in the change (app sha + manifests revisions); filters the timeline to it
	FirstTS  time.Time `json:"first_ts"` // earliest event
	LastTS   time.Time `json:"last_ts"`  // latest event
	Events   int       `json:"events"`   // events folded in
	Failed   bool      `json:"failed"`   // any failed/degraded event
	Deployed bool      `json:"deployed"` // any succeeded deploy

	Build  *ChangeStage  `json:"build,omitempty"` // state of this sha's builds, nil when none was ingested
	Stages []ChangeStage `json:"stages"`          // where the change stands per env

	// Other envs that have applied the commit itself, where it changed nothing.
	Unchanged []string `json:"unchanged,omitempty"`
}

// ChangeStage is a change's current state at one stop of its journey.
type ChangeStage struct {
	Env    string       `json:"env,omitempty"` // empty on the build
	Status model.Status `json:"status"`
	TS     time.Time    `json:"ts"`
	URL    string       `json:"url,omitempty"`
	// When it first got there, nil if that isn't known. TS is about the latest deploy.
	Arrived *time.Time `json:"arrived,omitempty"`
	// When an earlier version took its place, which runs there now.
	RolledBack *time.Time `json:"rolled_back,omitempty"`
	// Clusters deployed to in this env, whatever the outcome; empty on the build.
	Clusters []string `json:"clusters,omitempty"`
}

// target is what one deploy acts on. An env can hold several clusters, and one
// commit can ship several services; each has its own latest state.
type target struct{ env, cluster, service string }

// spot is where one version replaces another: a target, or one of the objects that a
// service consists of there.
type spot struct {
	target
	object string
}

// maybeOn limits a filter to what can have happened on a cluster. An event can lack the
// name of its own: what is done with Helm or kubectl often does, where Flux gives one.
func maybeOn(cluster string) []string {
	if cluster == "" {
		return nil
	}
	return []string{cluster, ""}
}

// covers reports whether what happened to a spot can have happened to o, which has a
// cluster or an object where s has none.
func (s spot) covers(o spot) bool {
	return s != o && s.env == o.env && s.service == o.service &&
		(s.cluster == "" || s.cluster == o.cluster) && (s.object == "" || s.object == o.object)
}

func spotOf(e model.Event) spot {
	s := spot{target: target{e.Env, e.Cluster, e.Service}}
	if e.Source == model.SourceFlux || e.Source == model.SourceArgoCD {
		if object, _, ok := strings.Cut(e.Title, ": "); ok { // HelmRelease shop/web: UpgradeSucceeded
			s.object = object
		}
	}
	return s
}

// stay is when a change came to a spot.
type stay struct {
	times    []time.Time // oldest first
	rollback bool        // the first was one: it had been there before
}

// and is a stay at two spots that are the same.
func (s stay) and(o stay) stay {
	switch {
	case len(o.times) == 0:
		return s
	case len(s.times) == 0 || o.times[0].Before(s.times[0]):
		s.rollback = o.rollback
	}
	s.times = slices.Concat(s.times, o.times)
	slices.SortFunc(s.times, time.Time.Compare)
	return s
}

// workflow is one of the builds a commit gets. Its runs replace each other; a
// lint run says nothing about the image build.
type workflow struct{ repo, service, name string }

// workflowName reads "Build" out of "Build #7 success (main)", the title CI runs
// are ingested with. Other titles are free text, which can differ per run, so
// they give no name.
func workflowName(title string) string {
	name, _, numbered := strings.Cut(title, " #")
	if !numbered {
		return ""
	}
	return name
}

// ChangesetsReport lists the changesets active in a window, newest-first by
// their most recent event. Events with no resolvable app sha (flux reconciles
// with no artifact, alerts) are not part of any changeset.
type ChangesetsReport struct {
	Since      time.Time   `json:"since"`
	Until      time.Time   `json:"until"`
	Changesets []Changeset `json:"changesets"`
}

// SortEnvs puts each change's envs in promotion order; empty = well-known names.
func (r *ChangesetsReport) SortEnvs(order []string) {
	compare := byStage(order)
	for _, c := range r.Changesets {
		slices.SortStableFunc(c.Envs, compare)
		slices.SortStableFunc(c.Unchanged, compare)
		slices.SortStableFunc(c.Stages, func(a, b ChangeStage) int { return compare(a.Env, b.Env) })
	}
}

type csAccum struct {
	sha       string // longest form seen
	title     string
	titleRank int
	services  set
	envs      set
	clusters  set
	owners    set
	repos     set
	actors    set
	kinds     set
	refs      set
	firstTS   time.Time
	lastTS    time.Time
	events    int
	last      string // id of the event added last, which can come once per place
	failed    bool
	deployed  bool
	builds    map[workflow]model.Event // latest run per workflow
	latest    map[target]model.Event   // latest deploy per target
	stays     map[spot]stay
}

// rankTitle prefers a merge's PR title, then the message of the commit itself, over
// anything else: they describe the change best. The push that only brings its image tag
// comes last.
func (a *csAccum) rankTitle(e model.Event) int {
	switch {
	case e.Kind == model.KindMerge:
		return 4
	case e.Kind == model.KindPush && refsMatch(e.Ref, a.sha):
		return 3
	case e.Kind == model.KindBuild:
		return 2
	case e.Kind.Deploys():
		return 1
	default:
		return 0
	}
}

func (a *csAccum) add(e model.Event, envReached bool) {
	if len(e.Ref) > len(a.sha) && refsMatch(e.Ref, a.sha) {
		a.sha = e.Ref // expand to the longest sha form
	}
	if r := a.rankTitle(e); r > a.titleRank || (r == a.titleRank && a.title == "") {
		a.title, a.titleRank = e.Title, r
		if m := mergedTitle.FindStringSubmatch(e.Title); m != nil {
			a.title = m[3] // the change's own title, without "PR #12 merged: "
		}
	}
	a.services.add(e.Service)
	a.owners.add(e.Owner)
	a.repos.add(e.Repo)
	a.actors.add(e.Actor)
	a.kinds.add(string(e.Kind))
	a.refs.add(e.Ref)
	if envReached {
		a.envs.add(e.Env)
		a.clusters.add(e.Cluster)
	}
	if a.firstTS.IsZero() || e.TS.Before(a.firstTS) {
		a.firstTS = e.TS
	}
	if e.TS.After(a.lastTS) {
		a.lastTS = e.TS
	}
	if e.ID != a.last {
		a.events++
		a.last = e.ID
	}
	if e.Status == model.StatusFailed || e.Status == model.StatusDegraded {
		a.failed = true
	}
	if e.Kind.Deploys() && e.Status == model.StatusSucceeded {
		a.deployed = true
	}
	if e.Kind == model.KindBuild {
		k := workflow{e.Repo, e.Service, workflowName(e.Title)}
		if prev, ok := a.builds[k]; !ok || !e.TS.Before(prev.TS) {
			a.builds[k] = e
		}
	}
	if e.Kind.Deploys() && e.Env != "" {
		k := target{e.Env, e.Cluster, e.Service}
		if prev, ok := a.latest[k]; !ok || !e.TS.Before(prev.TS) {
			a.latest[k] = e
		}
		if e.Status == model.StatusSucceeded {
			at := spotOf(e)
			s, ok := a.stays[at]
			s.rollback = s.rollback || !ok && e.Kind == model.KindRollback
			s.times = append(s.times, e.TS)
			a.stays[at] = s
		}
	}
}

func stageOf(e model.Event) ChangeStage {
	return ChangeStage{Env: e.Env, Status: e.Status, TS: e.TS, URL: e.URL}
}

// outranks decides which of two parallel states stands for both: broken over
// running over done, then the latest.
func (s ChangeStage) outranks(o ChangeStage) bool {
	rank := func(s model.Status) int {
		switch s {
		case model.StatusFailed, model.StatusDegraded:
			return 2
		case model.StatusStarted:
			return 1
		default:
			return 0
		}
	}
	if a, b := rank(s.Status), rank(o.Status); a != b {
		return a > b
	}
	return s.TS.After(o.TS)
}

// buildStage folds the latest run of every workflow into one state.
func (a *csAccum) buildStage() *ChangeStage {
	keys := make([]workflow, 0, len(a.builds))
	for k := range a.builds {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		x, y := keys[i], keys[j]
		if x.repo != y.repo {
			return x.repo < y.repo
		}
		return x.service < y.service || x.service == y.service && x.name < y.name
	})
	var out *ChangeStage
	for _, k := range keys {
		s := stageOf(a.builds[k])
		s.Env = "" // a build isn't in an env, even if a rule gave it one
		if out == nil || s.outranks(*out) {
			out = &s
		}
	}
	return out
}

// stages folds the latest state of every target into one stage per env.
func (a *csAccum) stages() []ChangeStage {
	byEnv := map[string]ChangeStage{}
	clusters := map[string]set{}
	targets := make([]target, 0, len(a.latest))
	for k := range a.latest {
		targets = append(targets, k)
	}
	// Fixed order, so equal timestamps can't flip the answer between requests.
	sort.Slice(targets, func(i, j int) bool {
		x, y := targets[i], targets[j]
		return x.cluster < y.cluster || x.cluster == y.cluster && x.service < y.service
	})
	for _, k := range targets {
		s := stageOf(a.latest[k])
		cur, ok := byEnv[k.env]
		if !ok {
			clusters[k.env] = set{}
		}
		clusters[k.env].add(k.cluster)
		if !ok || s.outranks(cur) {
			byEnv[k.env] = s
		}
	}
	arrived := map[string]time.Time{}
	for at, s := range a.stays {
		if first, ok := arrived[at.env]; !s.rollback && (!ok || s.times[0].Before(first)) {
			arrived[at.env] = s.times[0]
		}
	}
	out := make([]ChangeStage, 0, len(byEnv))
	for _, s := range byEnv {
		s.Clusters = clusters[s.Env].sorted()
		if at, ok := arrived[s.Env]; ok {
			s.Arrived = &at
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Env < out[j].Env })
	return out
}

// Changesets groups the window's build/merge/push/deploy events by the app
// commit sha they carry, mirroring `where`: a deploy joins via its artifact tag
// or via a manifests revision an intent bumped.
func Changesets(ctx context.Context, st *store.Store, tags *normalize.TagResolver, since, until time.Time, scope store.AggScope) (*ChangesetsReport, error) {
	evs, err := st.EventsInWindow(ctx, since, until,
		[]model.Kind{model.KindBuild, model.KindMerge, model.KindPush, model.KindDeploy, model.KindRollback})
	if err != nil {
		return nil, err
	}

	img, err := imagesAmong(ctx, st, evs, until)
	if err != nil {
		return nil, err
	}

	groups := map[string]*csAccum{}
	get := func(key, full string) *csAccum {
		g := groups[key]
		if g == nil {
			g = &csAccum{sha: full, services: set{}, envs: set{}, clusters: set{}, owners: set{}, repos: set{}, actors: set{}, kinds: set{}, refs: set{}, builds: map[workflow]model.Event{}, latest: map[target]model.Event{}, stays: map[spot]stay{}}
			groups[key] = g
		}
		return g
	}
	joinChanges(evs, tags, img, func(key, sha string, e model.Event) {
		get(key, sha).add(e, e.Kind.Deploys() && e.Status == model.StatusSucceeded)
	})
	// The pull request a listed change came from brings its title and author. Not
	// part of joinChanges, where it would move the start of lead time.
	for _, e := range evs {
		if e.Kind == model.KindMerge && hexRef.MatchString(e.Ref) && intentSha(e, tags) == "" {
			if g := groups[short(e.Ref)]; g != nil {
				g.title, g.titleRank = "", 0 // it beats the title of a promotion
				g.add(e, false)
			}
		}
	}

	unchanged, err := unchangedBy(ctx, st, groups)
	if err != nil {
		return nil, err
	}
	out := make([]Changeset, 0, len(groups))
	gotTo := map[string][]string{} // the envs, whether it is still there or not
	locate(groups)
	undone := undoneIn(groups)
	for key, g := range groups {
		stages := g.stages()
		gotTo[g.sha] = g.envs.sorted()
		for env, at := range undone[g] {
			delete(g.envs, env)
			if i := slices.IndexFunc(stages, func(s ChangeStage) bool { return s.Env == env }); i >= 0 && stages[i].Status == model.StatusSucceeded {
				stages[i].RolledBack = &at
			}
		}
		for _, s := range stages {
			delete(unchanged[key], s.Env)
		}
		out = append(out, Changeset{
			Sha:      g.sha,
			Title:    g.title,
			Services: g.services.sorted(),
			Envs:     g.envs.sorted(),
			Clusters: g.clusters.sorted(),
			Owners:   g.owners.sorted(),
			Repos:    g.repos.sorted(),
			Actors:   g.actors.sorted(),
			Kinds:    g.kinds.sorted(),
			Refs:     g.refs.sorted(),
			FirstTS:  g.firstTS,
			LastTS:   g.lastTS,
			Events:   g.events,
			Failed:   g.failed,
			Deployed: g.deployed,
			Build:    g.buildStage(),
			Stages:   stages,

			Unchanged: unchanged[key].sorted(),
		})
	}

	// Scope filter, changeset-level: keep changes that reached a scoped env or
	// cluster, touched a scoped service, and are owned by a scoped team.
	// (Event-level filtering would wrongly drop a change's build/merge, which
	// carry no env/cluster.)
	if len(scope.Envs) > 0 || len(scope.Clusters) > 0 || len(scope.Services) > 0 || len(scope.Owners) > 0 {
		kept := make([]Changeset, 0, len(out))
		for _, cs := range out {
			if anyIn(scope.Envs, gotTo[cs.Sha]) && anyIn(scope.Clusters, cs.Clusters) &&
				anyIn(scope.Services, cs.Services) && anyIn(scope.Owners, cs.Owners) {
				kept = append(kept, cs)
			}
		}
		out = kept
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastTS.After(out[j].LastTS) })

	return &ChangesetsReport{Since: since.UTC(), Until: until.UTC(), Changesets: out}, nil
}

// locate moves what happened to a spot that lacks a cluster or an object to the ones that
// it can have been.
func locate(groups map[string]*csAccum) {
	near := map[target][]spot{} // by env and service
	for _, g := range groups {
		for at := range g.stays {
			if k := (target{env: at.env, service: at.service}); !slices.Contains(near[k], at) {
				near[k] = append(near[k], at)
			}
		}
	}
	for _, spots := range near {
		for _, vague := range spots {
			for _, at := range spots {
				if !vague.covers(at) {
					continue
				}
				for _, g := range groups {
					if s, ok := g.stays[vague]; ok {
						g.stays[at] = g.stays[at].and(s)
					}
				}
			}
		}
		for _, vague := range spots {
			if slices.ContainsFunc(spots, vague.covers) {
				for _, g := range groups {
					delete(g.stays, vague)
				}
			}
		}
	}
}

// undoneIn finds the envs that each change is gone from because an earlier one runs there
// again, and since when.
func undoneIn(groups map[string]*csAccum) map[*csAccum]map[string]time.Time {
	now := map[spot]*csAccum{}
	last := func(g *csAccum, at spot) time.Time { times := g.stays[at].times; return times[len(times)-1] }
	for _, g := range groups {
		for at := range g.stays {
			other := now[at]
			if other == nil || last(g, at).After(last(other, at)) || last(g, at).Equal(last(other, at)) && g.sha < other.sha {
				now[at] = g
			}
		}
	}
	out := map[*csAccum]map[string]time.Time{}
	for _, g := range groups {
		still, gone := set{}, map[string]time.Time{}
		for at, s := range g.stays {
			runs := now[at].stays[at]
			if now[at] == g || !runs.rollback && !runs.times[0].Before(s.times[0]) {
				still.add(at.env)
				continue
			}
			for _, back := range runs.times {
				if back.After(last(g, at)) {
					if back.After(gone[at.env]) {
						gone[at.env] = back
					}
					break
				}
			}
		}
		for env := range still {
			delete(gone, env)
		}
		out[g] = gone
	}
	return out
}

// unchangedBy finds the envs where the commits, given by their short shas, were applied
// and changed nothing.
func unchangedBy(ctx context.Context, st *store.Store, groups map[string]*csAccum) (map[string]set, error) {
	reconciles, err := st.EventsByShortRefs(ctx, slices.Collect(maps.Keys(groups)), []model.Kind{model.KindReconcile})
	if err != nil {
		return nil, err
	}
	byCommit := map[string][]model.Event{}
	for _, r := range reconciles {
		byCommit[short(r.Ref)] = append(byCommit[short(r.Ref)], r)
	}
	out := map[string]set{}
	for commit, reconciles := range byCommit {
		services := set{}
		for t := range groups[commit].latest {
			services.add(t.service)
		}
		out[commit] = sumUp(reconciles, services).unchanged
	}
	return out, nil
}

// joinChanges works out which app commit each event belongs to, and calls visit
// with that commit's short sha, the longest form this event knows, and the event.
// Intents and builds come first, in the order given, then deploys. Events that
// lead to no commit are skipped, and one that sets tags in several places is visited
// for each.
func joinChanges(evs []model.Event, tags *normalize.TagResolver, img *images, visit func(key, sha string, e model.Event)) {
	releases := set{} // short shas of commits that somebody says bring another one
	for _, e := range evs {
		if (e.Kind == model.KindMerge || e.Kind == model.KindPush) && e.Ref != "" && bringsOther(e, tags) {
			releases.add(short(e.Ref))
		}
	}
	known := set{}                         // short shas visited so far
	promotions := map[string][]promotion{} // by short manifests revision
	var deploys []model.Event

	// Pass 1: intents and builds anchor the shas. A merge/push whose sha came
	// from a payload bump (not its own ref) maps its ref (a manifests revision)
	// to the sha, so a deploy of that revision joins the same change.
	for _, e := range evs {
		switch e.Kind {
		case model.KindDeploy, model.KindRollback:
			deploys = append(deploys, e)
			continue
		case model.KindBuild, model.KindMerge:
		case model.KindPush:
			if releases[short(e.Ref)] && !bringsOther(e, tags) {
				continue // the same commit as the git host tells of it, without what it brings
			}
		default:
			continue
		}
		for _, e := range byPlace(e) {
			sha := intentSha(e, tags)
			if sha == "" {
				promotions[short(e.Ref)] = append(promotions[short(e.Ref)], promotionsOf(e, tags)...)
				continue
			}
			key := short(sha)
			known.add(key)
			visit(key, sha, e)
			if e.Ref != "" && !refsMatch(e.Ref, sha) {
				promotions[short(e.Ref)] = append(promotions[short(e.Ref)], promotion{e.Ref, place{e.Service, e.Env}, key})
			}
		}
	}

	// Pass 2: attach deploys via the image they run, a manifests revision that
	// promoted a change to their env, or a ref that is itself the app sha (e.g. dev
	// image-automation).
	for _, d := range deploys {
		sha := img.appSha(tags, d)
		if sha == "" {
			sha = promotedSha(promotions[short(d.Ref)], d)
		}
		if sha == "" && hexRef.MatchString(d.Ref) && known[short(d.Ref)] {
			sha = d.Ref
		}
		if sha == "" {
			continue
		}
		known.add(short(sha))
		visit(short(sha), sha, d)
	}
}

// bringsOther reports whether a merge or push sets a tag that names a commit, which is never
// its own.
func bringsOther(e model.Event, tags *normalize.TagResolver) bool {
	return slices.ContainsFunc(promotionsOf(e, tags), func(p promotion) bool { return p.sha != "" })
}

// sameEnv reports whether two envs can be one: "" is unknown.
func sameEnv(a, b string) bool { return a == "" || b == "" || a == b }

// intentSha resolves the app sha a build/merge/push carries: a build's or push's
// hex ref, or the tag that a merge or push sets.
func intentSha(e model.Event, tags *normalize.TagResolver) string {
	if e.Artifact != "" {
		if s := tags.Resolve(e.Artifact); s != "" {
			return s
		}
	}
	if e.Kind == model.KindMerge || e.Kind == model.KindPush {
		if s := firstBumpSha(e.Payload, tags); s != "" {
			return s
		}
	}
	if (e.Kind == model.KindBuild || e.Kind == model.KindPush) && hexRef.MatchString(e.Ref) {
		return e.Ref
	}
	return ""
}

// bumpedTags lists the image tags a merge or push payload introduces.
func bumpedTags(payload string) []string {
	bumps := (&model.Event{Payload: payload}).ImageBumps()
	tags := make([]string, 0, len(bumps))
	for _, b := range bumps {
		if b.New != "" { // of a file that couldn't be understood
			tags = append(tags, b.New)
		}
	}
	return tags
}

// firstBumpSha returns the sha the first resolvable image bump in payload maps
// to, "" when none.
func firstBumpSha(payload string, tags *normalize.TagResolver) string {
	for _, tag := range bumpedTags(payload) {
		if s := tags.Resolve(tag); s != "" {
			return s
		}
	}
	return ""
}

// anyIn reports whether any wanted value appears in have. An empty want is
// unconstrained (matches anything).
func anyIn(want, have []string) bool {
	return len(want) == 0 || slices.ContainsFunc(want, func(w string) bool { return slices.Contains(have, w) })
}

// set is a small string set with sorted, [] (never nil) output.
type set map[string]bool

func (s set) add(v string) {
	if v != "" {
		s[v] = true
	}
}

func (s set) sorted() []string {
	out := slices.AppendSeq(make([]string, 0, len(s)), maps.Keys(s))
	slices.Sort(out)
	return out
}
