package query

import (
	"cmp"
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
	Author   string    `json:"author"`   // of the commit's merge > push > build; "" if only its deploys are known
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
	// The envs that all of its files belong to, so that it waits for no other. Empty if it can
	// be about others as well.
	OnlyFor []string `json:"only_for,omitempty"`
	// Other envs that run a newer version, when nobody can tell whether it has the change.
	Replaced []string `json:"replaced,omitempty"`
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
	// Names of services that don't run in the last environment of the promotion order. Only
	// AddWaiting fills it in.
	Absent []string `json:"absent,omitempty"`
}

// SortEnvs puts each change's envs in promotion order; empty = well-known names.
func (r *ChangesetsReport) SortEnvs(order []string) {
	compare := byStage(order)
	for _, c := range r.Changesets {
		slices.SortStableFunc(c.Envs, compare)
		slices.SortStableFunc(c.Unchanged, compare)
		slices.SortStableFunc(c.OnlyFor, compare)
		slices.SortStableFunc(c.Replaced, compare)
		slices.SortStableFunc(c.Stages, func(a, b ChangeStage) int { return compare(a.Env, b.Env) })
	}
}

type csAccum struct {
	sha       string // longest form seen
	title     string
	titleRank int
	author    string
	wroteRank int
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
}

// rankTitle prefers the title of its pull request, then the message of the commit itself, over
// anything else: they describe the change best. What only brings its image tag says less.
func (a *csAccum) rankTitle(e model.Event) int {
	switch {
	case e.Kind == model.KindMerge && refsMatch(e.Ref, a.sha):
		return 5
	case e.Kind == model.KindPush && refsMatch(e.Ref, a.sha):
		return 4
	case e.Kind == model.KindMerge:
		return 3
	case e.Kind == model.KindBuild:
		return 2
	case e.Kind.Deploys():
		return 1
	default:
		return 0
	}
}

// rankAuthor prefers who opened the pull request, then who pushed the commit, over who
// started its build. Any other event only says who brought the change somewhere.
func (a *csAccum) rankAuthor(e model.Event) int {
	switch {
	case e.Actor == "" || !refsMatch(e.Ref, a.sha):
		return 0
	case e.Kind == model.KindMerge:
		return 3
	case e.Kind == model.KindPush:
		return 2
	case e.Kind == model.KindBuild:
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
	if r := a.rankAuthor(e); r > a.wroteRank {
		a.author, a.wroteRank = e.Actor, r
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
func (a *csAccum) stages(stays stays) []ChangeStage {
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
	out := make([]ChangeStage, 0, len(byEnv))
	for _, s := range byEnv {
		s.Clusters = clusters[s.Env].sorted()
		if at, ok := stays.arrived[s.Env]; ok {
			s.Arrived = &at
		}
		if at, ok := stays.gone[s.Env]; ok && s.Status == model.StatusSucceeded {
			s.RolledBack = &at
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Env < out[j].Env })
	return out
}

// Changesets lists the changes of a window, and how far each of them got: a deploy brings
// the commit that its image was built from, or its manifests, and what was merged before.
func Changesets(ctx context.Context, st *store.Store, tags *normalize.TagResolver, since, until time.Time, scope store.AggScope, previews model.Previews) (*ChangesetsReport, error) {
	evs, err := st.HistoryInWindow(ctx, since, until, changeKinds)
	if err != nil {
		return nil, err
	}
	return changesetsOf(ctx, st, tags, evs, since, until, scope, previews)
}

var changeKinds = slices.Concat(commitKinds, model.DeployKinds)

// changesetsOf takes the events of a window, oldest first.
func changesetsOf(ctx context.Context, st *store.Store, tags *normalize.TagResolver, evs []model.Event, since, until time.Time, scope store.AggScope, previews model.Previews) (*ChangesetsReport, error) {
	before, err := ranBefore(ctx, st, since)
	if err != nil {
		return nil, err
	}
	img, err := imagesAmong(ctx, st, slices.Concat(evs, before), until)
	if err != nil {
		return nil, err
	}
	j, err := journeyIn(ctx, st, tags, img, evs, before, since)
	if err != nil {
		return nil, err
	}

	groups := map[string]*csAccum{}
	j.tell(func(s stop) {
		g := groups[s.key]
		if g == nil {
			g = &csAccum{sha: s.sha, services: set{}, envs: set{}, clusters: set{}, owners: set{}, repos: set{}, actors: set{}, kinds: set{}, refs: set{}, builds: map[workflow]model.Event{}, latest: map[target]model.Event{}}
			groups[s.key] = g
		}
		if s.event.Kind.Deploys() && titledByTool(s.event) {
			version := img.tag(s.event)
			if version == "" && s.event.Artifact != "" {
				version = versionOf(s.event)
			}
			s.event.Title = cmp.Or(version, s.event.Title)
		}
		g.add(s.event, s.event.Kind.Deploys() && s.event.Status == model.StatusSucceeded)
	})

	unchanged, err := unchangedBy(ctx, st, j, groups)
	if err != nil {
		return nil, err
	}
	deployed, err := deployedEnvs(ctx, st)
	if err != nil {
		return nil, err
	}
	out := make([]Changeset, 0, len(groups))
	gotTo := map[string][]string{} // the envs, whether it is still there or not
	for key, g := range groups {
		stays := g.stays(j, key)
		stages := g.stages(stays)
		gotTo[g.sha] = g.envs.sorted()
		for env := range stays.gone {
			delete(g.envs, env)
		}
		for _, s := range stages {
			delete(unchanged[key], s.Env)
		}
		out = append(out, Changeset{
			Sha:      g.sha,
			Title:    g.title,
			Author:   g.author,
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
			OnlyFor:   j.onlyFor(key, deployed).sorted(),
			Replaced:  replacedIn(j, groups, key, previews),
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
	slices.SortFunc(out, func(a, b Changeset) int {
		return cmp.Or(b.LastTS.Compare(a.LastTS), b.FirstTS.Compare(a.FirstTS), cmp.Compare(a.Sha, b.Sha))
	})

	return &ChangesetsReport{Since: since.UTC(), Until: until.UTC(), Changesets: out}, nil
}

// ranBefore is what ran everywhere when a period began.
func ranBefore(ctx context.Context, st *store.Store, since time.Time) ([]model.Event, error) {
	before := since.Add(-time.Millisecond)
	envs, err := st.Envs(ctx, before)
	if err != nil {
		return nil, err
	}
	return st.LatestSucceededPerCluster(ctx, envs, before, store.AggScope{})
}

// replacedIn finds the envs where all services of a change run a newer version, but nobody
// can tell whether that has it.
func replacedIn(j *journey, groups map[string]*csAccum, key string, previews model.Previews) []string {
	c := groups[key]
	// A change that only its promotions or deploys tell of was made before the period.
	told := func(key string) bool { n := j.from.line.commits[key]; return n != nil && len(n.told) > 0 }
	newer := func(other string) bool {
		if groups[other] == nil || told(other) != told(key) {
			return groups[other] != nil && told(other)
		}
		return groups[other].firstTS.After(c.firstTS)
	}
	out := set{}
	for env := range j.inEnv {
		if env == "" || c.envs[env] || previews.Match(env) || len(c.services) == 0 {
			continue
		}
		passed := true
		for service := range c.services {
			passed = passed && slices.ContainsFunc(j.spots(env, service), func(at spot) bool {
				runs := j.runs[at]
				now := runs[len(runs)-1]
				has, known := j.has(now, key)
				return !has && !known && slices.ContainsFunc(now.changes, newer)
			})
		}
		if passed {
			out.add(env)
		}
	}
	return out.sorted()
}

// stays say by environment when a change arrived, and since when an earlier version runs
// there again.
type stays struct{ arrived, gone map[string]time.Time }

func (a *csAccum) stays(j *journey, key string) stays {
	s := stays{map[string]time.Time{}, map[string]time.Time{}}
	still := set{}
	for t := range a.latest {
		for _, at := range j.spots(t.env, t.service) {
			came, left, was := j.stay(at, key)
			if !was {
				continue
			}
			if first, ok := s.arrived[t.env]; !came.IsZero() && (!ok || came.Before(first)) {
				s.arrived[t.env] = came
			}
			if left.IsZero() {
				still.add(t.env)
			} else if left.After(s.gone[t.env]) {
				s.gone[t.env] = left
			}
		}
	}
	for env := range still {
		delete(s.gone, env)
	}
	return s
}

// unchangedBy finds the envs where the commits, given by their short shas, were applied
// and changed nothing. That says nothing about one that arrives with an image.
func unchangedBy(ctx context.Context, st *store.Store, j *journey, groups map[string]*csAccum) (map[string]set, error) {
	reconciles, err := st.EventsByShortRefs(ctx, slices.Collect(maps.Keys(groups)), []model.Kind{model.KindReconcile})
	if err != nil {
		return nil, err
	}
	byCommit := map[string][]model.Event{}
	for _, r := range reconciles {
		byCommit[short(r.Ref)] = append(byCommit[short(r.Ref)], r)
	}
	out := map[string]set{}
	for commit, g := range groups {
		if !j.arrivesApplied(commit) {
			continue
		}
		services := set{}
		for t := range g.latest {
			services.add(t.service)
		}
		out[commit] = sumUp(byCommit[commit], services).unchanged
	}
	return out, nil
}

// sameEnv reports whether two envs can be one: "" is unknown.
func sameEnv(a, b string) bool { return a == "" || b == "" || a == b }

// intentSha is the change that a build, merge or push is about: the tag that it sets, or its
// own commit.
func intentSha(e model.Event, tags *normalize.TagResolver) string {
	if e.Artifact != "" {
		if s := tags.Commit(e.Artifact, e.Service); s != "" {
			return s
		}
	}
	if e.Kind == model.KindMerge || e.Kind == model.KindPush {
		if s := firstBumpSha(e.Payload, e.Service, tags); s != "" {
			return s
		}
	}
	if hexRef.MatchString(e.Ref) {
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

// firstBumpSha returns the commit of the first image tag in a payload that leads to one, ""
// when none does.
func firstBumpSha(payload, service string, tags *normalize.TagResolver) string {
	for _, tag := range bumpedTags(payload) {
		if s := tags.Commit(tag, service); s != "" {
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
