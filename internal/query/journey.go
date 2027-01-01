package query

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// journey tells which changes the deploys of a period brought: a version holds everything
// that was merged before the commit it was built from.
type journey struct {
	from    *origins
	commits []model.Event // builds, merges and pushes; the last ones are from before the period
	older   int           // where those begin
	deploys []model.Event // oldest first
	before  []model.Event // what ran in each place when the period began

	services map[string]set // by repo, those that are built from it
	applied  map[string]set // by repo, those whose manifests are there
	inEnv    map[string]set // services by environment

	config map[string]bool // short shas of changes that came with the manifests
	runs   map[spot][]ran
	near   map[target][]spot // by env and service
}

// ran is a deploy that worked.
type ran struct {
	at       time.Time
	changes  []string // the short shas of those that it belongs to by itself, see itsOwn
	app      string   // the commit of the application, "" when that isn't known
	made     []string // the commits of its manifests and chart
	rollback bool
	first    bool // nobody knows what was there before
	unsure   bool // since when the application is there isn't known either
}

// stop is one event on the way of a change.
type stop struct {
	key, sha string // of the change: its short sha, and the longest that this event knows
	event    model.Event
	unsure   bool // a deploy that the change may have been there before
	applied  bool // it came as manifests, not in an image
}

// journeyIn takes the events of a period, oldest first, and what ran when it began.
func journeyIn(ctx context.Context, st *store.Store, tags *normalize.TagResolver, img *images, events, before []model.Event, since time.Time) (*journey, error) {
	j := &journey{
		from: newOrigins(tags, img), before: before,
		services: map[string]set{}, applied: map[string]set{}, inEnv: map[string]set{}, runs: map[spot][]ran{},
		config: map[string]bool{},
	}
	learn := func(events []model.Event) {
		for _, e := range events {
			if _, known := j.from.heard[e.ID]; !known {
				j.commits = append(j.commits, e)
				j.from.learn(e)
			}
		}
	}
	for _, e := range events {
		switch e.Kind {
		case model.KindDeploy, model.KindRollback:
			j.deploys = append(j.deploys, e)
		case model.KindBuild, model.KindMerge, model.KindPush:
			learn([]model.Event{e})
		}
	}
	j.older = len(j.commits)

	// The commits that were deployed can be older: first the manifests, which can say
	// what the application is.
	all := slices.Concat(before, j.deploys)
	for _, commits := range []func(model.Event) []string{j.made, func(d model.Event) []string { return []string{j.from.app(d)} }} {
		missing := set{}
		for _, d := range all {
			for _, sha := range commits(d) {
				if hexRef.MatchString(sha) && j.from.line.commits[short(sha)] == nil {
					missing.add(short(sha))
				}
			}
		}
		older, err := st.EventsByShortRefs(ctx, missing.sorted(), commitKinds)
		if err != nil {
			return nil, err
		}
		learn(older)
	}
	for repo, from := range j.gaps(since) {
		older, err := st.RepoEventsInWindow(ctx, repo, from, since, commitKinds)
		if err != nil {
			return nil, err
		}
		learn(older)
	}

	add := func(m map[string]set, key, service string) {
		if key != "" {
			if m[key] == nil {
				m[key] = set{}
			}
			m[key].add(service)
		}
	}
	repo := func(sha string) string {
		if n := j.from.line.commits[short(sha)]; n != nil {
			return n.repo
		}
		return ""
	}
	deployed := set{}
	for _, d := range all {
		deployed.add(d.Service)
		add(j.inEnv, d.Env, d.Service)
		add(j.services, repo(j.from.app(d)), d.Service)
		for _, sha := range j.made(d) {
			add(j.applied, repo(sha), d.Service)
		}
	}
	for _, e := range j.commits {
		if e.Kind == model.KindBuild && deployed[e.Service] {
			add(j.services, e.Repo, e.Service)
		}
	}
	return j, nil
}

// made are the commits of a deploy's manifests and chart, by their short shas.
func (j *journey) made(d model.Event) []string {
	app := j.from.app(d)
	gitops := d.Source == model.SourceFlux || d.Source == model.SourceArgoCD
	if ownCommit(d) || !gitops && app == "" {
		return nil
	}
	var out []string
	for _, ref := range madeOf(d) {
		if hexRef.MatchString(ref) && (gitops || !refsMatch(ref, app)) {
			out = append(out, short(ref))
		}
	}
	return out
}

// itsOwn are the changes that a deploy belongs to by itself, whatever came before: the commit
// of its application or, when its image names none, the merge that set that image.
func (j *journey) itsOwn(d model.Event) []string {
	change := j.from.of(d)
	if by := j.from.img.of(d).by; j.from.app(d) == "" && by != "" && !refsMatch(by, change) {
		return []string{change, by}
	}
	return []string{change}
}

// gaps finds the repos of which something can have been merged before the period and
// deployed in it, and since when.
func (j *journey) gaps(since time.Time) map[string]time.Time {
	out := map[string]time.Time{}
	running := map[target]string{}
	for _, d := range j.before {
		running[target{d.Env, d.Cluster, d.Service}] = short(j.from.app(d))
	}
	for _, d := range j.deploys {
		was, app := running[target{d.Env, d.Cluster, d.Service}], short(j.from.app(d))
		to := j.from.line.commits[app]
		if was == "" || was == app || to == nil || to.repo == "" {
			continue
		}
		repo, at := to.repo, time.Time{} // all that the ledger has came after a commit that it hasn't
		if n := j.from.line.commits[was]; n != nil && n.repo != "" && len(n.told) > 0 {
			repo, at = n.repo, n.at
		}
		if !at.Before(since) {
			continue
		}
		if from, ok := out[repo]; !ok || at.Before(from) {
			out[repo] = at
		}
	}
	return out
}

// there is what a place has had so far.
type there struct {
	app              string   // of the last deploy
	made             []string // of the last deploy
	news, config     []*node
	arrived, applied arrived
	known            bool // something ran there before
	unsure           bool // about when the news came
}

// arrived are the commits that got to a place.
type arrived struct {
	upTo map[string]int // by repo
	more map[*node]bool
}

func (a *arrived) add(h *holding) {
	if a.upTo == nil {
		a.upTo, a.more = map[string]int{}, map[*node]bool{}
	}
	if upTo, ok := a.upTo[h.repo]; !ok || h.upTo > upTo {
		a.upTo[h.repo] = h.upTo
	}
	for n := range h.more {
		a.more[n] = true
	}
}

// missing lists what is in a version and hasn't arrived, oldest first.
func (a *arrived) missing(l *lineage, h *holding) []*node {
	next := 0
	if upTo, ok := a.upTo[h.repo]; ok {
		next = upTo + 1
	}
	var out []*node
	for n := range h.more {
		if !a.more[n] && (n.pos < 0 || n.pos >= next) {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(x, y *node) int { return cmp.Or(x.at.Compare(y.at), cmp.Compare(x.sha, y.sha)) })
	if h.upTo < next {
		return out
	}
	for _, came := range l.of(h.repo).came[next : h.upTo+1] {
		for _, n := range came {
			if !a.more[n] {
				out = append(out, n)
			}
		}
	}
	return out
}

func (p *there) arrive(l *lineage) {
	if p.app != "" {
		p.arrived.add(l.holds(p.app))
	}
	for _, sha := range p.made {
		p.applied.add(l.holds(sha))
	}
	p.known = true
}

// next takes in a deploy, and works out what comes with it.
func (j *journey) next(p *there, d model.Event) {
	l := j.from.line
	if app := short(j.from.app(d)); app != "" && app != p.app {
		p.app, p.unsure = app, !p.known
		p.news = p.arrived.missing(l, l.holds(app))
	}
	if made := j.made(d); len(made) > 0 && !slices.Equal(made, p.made) {
		p.made, p.config = made, nil
		for _, sha := range made {
			for _, n := range p.applied.missing(l, l.holds(sha)) {
				if j.arrivesApplied(n.sha) && (n.sha == sha || j.configures(n, d)) {
					p.config = append(p.config, n)
				}
			}
		}
	}
}

// journeyOf follows one commit since it was merged. It is nil when nobody told of that, or
// when the commit only brings another one somewhere.
func journeyOf(ctx context.Context, st *store.Store, tags *normalize.TagResolver, sha string, told []model.Event) (*journey, error) {
	var at time.Time
	repo := ""
	for _, e := range told {
		if !refsMatch(e.Ref, sha) {
			continue
		}
		if slices.ContainsFunc(promotionsOf(e, tags), func(p promotion) bool { return p.sha != "" }) {
			return nil, nil
		}
		if repo = cmp.Or(repo, e.Repo); at.IsZero() || e.TS.Before(at) {
			at = e.TS
		}
	}
	if repo == "" {
		return nil, nil
	}
	events, err := st.RepoEventsInWindow(ctx, repo, at, time.Time{}, commitKinds)
	if err != nil {
		return nil, err
	}
	deploys, err := st.HistoryInWindow(ctx, at, time.Time{}, model.DeployKinds)
	if err != nil {
		return nil, err
	}
	before, err := ranBefore(ctx, st, at)
	if err != nil {
		return nil, err
	}
	events = append(events, deploys...)
	img, err := imagesAmong(ctx, st, slices.Concat(events, before), time.Time{})
	if err != nil {
		return nil, err
	}
	j, err := journeyIn(ctx, st, tags, img, events, before, at)
	if err == nil {
		j.from.nothing[short(sha)] = false // it is what was asked for
	}
	return j, err
}

// tell calls visit with everything that is known of each change: first its builds, merges and
// pushes, in the order they were given, and then the deploys. An event that sets tags in several
// places is visited for each. Events that lead to no change are left out.
func (j *journey) tell(visit func(stop)) {
	var stops []stop
	wanted := set{}
	stopAt := func(s stop) {
		if s.sha == "" || j.from.noChange(short(s.sha)) {
			return
		}
		s.key = short(s.sha)
		wanted.add(s.key)
		stops = append(stops, s)
	}
	places := map[target]*there{}
	at := func(d model.Event) *there {
		k := target{d.Env, d.Cluster, d.Service}
		if places[k] == nil {
			places[k] = &there{}
		}
		return places[k]
	}
	for _, d := range j.before {
		p := at(d)
		p.app, p.made = short(j.from.app(d)), j.made(d)
		p.arrive(j.from.line)
	}
	for _, d := range j.deploys {
		for _, change := range j.itsOwn(d) {
			if hexRef.MatchString(change) {
				j.from.known.add(short(change))
				j.from.itself.add(short(change))
			}
		}
	}
	type partly struct {
		n   *node
		env string
	}
	parts := map[partly]*partial{}
	for _, d := range j.deploys {
		p := at(d)
		first := !p.known
		j.next(p, d)
		r := j.ran(d)
		for _, change := range j.itsOwn(d) {
			stopAt(stop{sha: change, event: d, applied: !refsMatch(change, j.from.app(d))})
		}
		for _, n := range p.config {
			j.config[n.sha] = true
			if !slices.Contains(r.changes, n.sha) {
				stopAt(stop{sha: n.sha, event: d, unsure: first && !slices.Contains(p.made, n.sha), applied: true})
			}
		}
		for _, n := range p.news {
			if slices.Contains(r.changes, n.sha) || len(p.made) > 0 && j.from.onlyManifests(n) {
				continue // an image doesn't bring manifests
			}
			s := stop{sha: n.sha, event: d, unsure: p.unsure || d.WasThere()}
			about := j.about(n)
			switch {
			case !about[d.Service]:
			case len(about) == 1 || !worked(d):
				stopAt(s)
			default:
				k := partly{n, d.Env}
				if parts[k] == nil {
					parts[k] = &partial{in: set{}}
				}
				for _, s := range parts[k].add(s, about, j.inEnv[d.Env]) {
					stopAt(s)
				}
			}
		}
		if worked(d) {
			p.arrive(j.from.line)
			if d.Env != "" && len(r.changes) > 0 {
				r.first, r.unsure = first || d.WasThere(), p.unsure || d.WasThere()
				j.runs[spotOf(d)] = append(j.runs[spotOf(d)], r)
			}
		}
	}
	j.locate()

	for i, e := range j.commits {
		about := func(sha string, e model.Event) {
			if key := short(sha); key != "" && !j.from.noChange(key) && (i < j.older || wanted[key]) {
				visit(stop{key: key, sha: sha, event: e})
			}
		}
		own := !j.from.heard[e.ID]
		for _, part := range byPlace(e) {
			sha := intentSha(part, j.from.tags)
			about(sha, part)
			own = own || refsMatch(sha, e.Ref)
		}
		if !own { // it can bring something else as well
			about(e.Ref, e)
		}
	}
	for _, s := range stops {
		visit(s)
	}
}

// partial is a change that some services of its repo have in an environment. Which of them
// it is about isn't known, so it is there once all have it.
type partial struct {
	in    set
	stops []stop
	all   bool
}

func (p *partial) add(s stop, about, inEnv set) []stop {
	if p.all {
		return []stop{s}
	}
	p.in.add(s.event.Service)
	p.stops = append(p.stops, s)
	for service := range about {
		if inEnv[service] && !p.in[service] {
			return nil
		}
	}
	p.all = true
	return p.stops
}

// about are the services that a commit can have changed: those that its events name or,
// where they name none, all that are built from its repo.
func (j *journey) about(n *node) set {
	built := j.services[n.repo]
	out := set{}
	for s := range n.services {
		if built[s] {
			out.add(s)
		}
	}
	if len(out) == 0 {
		return built
	}
	return out
}

// configures reports whether a commit is known to be about the place of a deploy.
func (j *journey) configures(n *node, d model.Event) bool {
	return slices.ContainsFunc(n.told, func(e model.Event) bool {
		return slices.ContainsFunc(e.Everywhere(), func(p model.Place) bool {
			return p.Env != "" && p.Env == d.Env && (p.Service == d.Service || len(j.applied[n.repo]) == 1)
		})
	})
}

// arrivesApplied reports whether a commit is where its manifests are applied. Others take
// an image.
func (j *journey) arrivesApplied(sha string) bool {
	n := j.from.line.commits[sha]
	return n == nil || len(j.services[n.repo]) == 0 || j.from.onlyManifests(n)
}

func (j *journey) ran(d model.Event) ran {
	r := ran{at: d.TS, app: short(j.from.app(d)), made: j.made(d), rollback: d.Kind == model.KindRollback}
	for _, change := range j.itsOwn(d) {
		if change != "" {
			r.changes = append(r.changes, short(change))
		}
	}
	return r
}

// has reports whether a deploy has a change in it. known is false when nobody can tell.
func (j *journey) has(r ran, sha string) (has, known bool) {
	if slices.Contains(r.changes, sha) {
		return true, true
	}
	n := j.from.line.commits[sha]
	if n == nil || n.repo == "" || len(n.told) == 0 {
		return false, false
	}
	j.from.line.of(n.repo)
	in := r.made
	if r.app != "" && !j.config[sha] {
		in = []string{r.app}
	}
	for _, commit := range in {
		h := j.from.line.holds(commit)
		if h.has(n) {
			return true, true
		}
		known = known || h.upTo >= 0 && h.repo == n.repo && (n.pos >= 0 || n.other)
	}
	return false, known
}

// stay is how long a change was in a spot. The times are zero when it isn't known when it
// came, and while it is still there.
func (j *journey) stay(at spot, sha string) (came, left time.Time, was bool) {
	runs := j.runs[at]
	first, last := -1, -1
	for i, r := range runs {
		if has, _ := j.has(r, sha); has {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if last < 0 {
		return came, left, false
	}
	r := runs[first]
	unsure := r.unsure
	if j.config[sha] {
		unsure = r.first
	}
	if !r.rollback && (!unsure || slices.Contains(r.changes, sha)) {
		came = r.at
	}
	// Nobody can tell which of several in the same second came last.
	for _, now := range slices.Backward(runs[last+1:]) {
		if !now.at.Equal(runs[len(runs)-1].at) {
			break
		}
		if _, known := j.has(now, sha); known {
			return came, runs[last+1].at, true
		}
		same := func(r ran) bool { return slices.Equal(r.changes, now.changes) }
		if i := slices.IndexFunc(runs, same); runs[i].rollback || i < first {
			return came, runs[last+1+slices.IndexFunc(runs[last+1:], same)].at, true
		}
	}
	return came, left, true // a later one, which has it as far as anyone knows
}

// spots are those where a service runs in an environment.
func (j *journey) spots(env, service string) []spot {
	return j.near[target{env: env, service: service}]
}

// locate moves what ran in a spot that lacks a cluster or an object to the ones that it can
// have been.
func (j *journey) locate() {
	j.near = map[target][]spot{}
	for at := range j.runs {
		k := target{env: at.env, service: at.service}
		j.near[k] = append(j.near[k], at)
	}
	for k, spots := range j.near {
		var vague []spot
		for _, v := range spots {
			for _, at := range spots {
				if v.covers(at) {
					j.runs[at] = append(j.runs[at], j.runs[v]...)
					slices.SortStableFunc(j.runs[at], func(a, b ran) int { return a.at.Compare(b.at) })
				}
			}
			if slices.ContainsFunc(spots, v.covers) {
				vague = append(vague, v)
			}
		}
		for _, v := range vague {
			delete(j.runs, v)
		}
		j.near[k] = slices.DeleteFunc(spots, func(at spot) bool { return slices.Contains(vague, at) })
	}
}

// deploysWith are those that brought a change.
func (j *journey) deploysWith(sha string) []model.Event {
	var out []model.Event
	if j != nil {
		j.tell(func(s stop) {
			if s.key == short(sha) && s.event.Kind.Deploys() {
				out = append(out, s.event)
			}
		})
	}
	return out
}

// inDeploy reports whether a deploy has a change in it. known is false when nobody can tell.
func (j *journey) inDeploy(d model.Event, sha string) (has, known bool) {
	if j == nil {
		return false, false
	}
	return j.has(j.ran(d), short(sha))
}

// promotionOf is the merge or push that set the image of a deploy, nil when none did.
func (j *journey) promotionOf(d model.Event) *model.Event {
	img := j.from.img.of(d)
	if img.by == "" {
		return nil
	}
	for _, parts := range slices.Backward(j.from.img.bumps) {
		if refsMatch(parts[0].event.Ref, img.by) {
			return parts[0].event
		}
	}
	return nil
}

// without says what runs in the environments that a commit hasn't got to.
func (j *journey) without(ctx context.Context, st *store.Store, r *WhereReport, previews model.Previews) ([]string, error) {
	if j == nil || j.from.line.commits[short(r.Sha)] == nil || j.arrivesApplied(short(r.Sha)) {
		return nil, nil
	}
	envs := set{}
	for env := range j.inEnv {
		if env != "" && !previews.Match(env) && !r.noted[env] && !slices.ContainsFunc(r.Envs, func(we WhereEnv) bool { return we.Env == env }) {
			envs.add(env)
		}
	}
	running, err := st.LatestSucceededPerCluster(ctx, envs.sorted(), time.Time{}, store.AggScope{})
	if err != nil {
		return nil, err
	}
	about := j.about(j.from.line.commits[short(r.Sha)])
	in := map[string]set{} // by version, the environments
	for _, d := range running {
		if has, known := j.inDeploy(d, r.Sha); about[d.Service] && known && !has {
			version := cmp.Or(j.from.img.tag(d), versionOf(d))
			if len(about) > 1 {
				version = d.Service + " " + version
			}
			if in[version] == nil {
				in[version] = set{}
			}
			in[version].add(d.Env)
		}
	}
	var out []string
	for _, version := range slices.Sorted(maps.Keys(in)) {
		out = append(out, fmt.Sprintf("not in %s yet, where %s runs", model.Names(in[version].sorted()), version))
	}
	return out, nil
}
