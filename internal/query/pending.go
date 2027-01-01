package query

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// PendingInput asks what promoting From to To would ship.
type PendingInput struct {
	From, To string    // environments, such as staging and prod
	At       time.Time // as of this moment; zero means now
	Now      time.Time
	Scope    store.AggScope // services and owners

	Migrations *normalize.MigrationFiles // nil knows the usual ones

	ChangesOnly bool // leaves out how the next versions have done so far
}

// PendingReport is what would go out if everything running in From were promoted.
type PendingReport struct {
	From     string           `json:"from"`
	To       string           `json:"to"`
	AsOf     time.Time        `json:"as_of"`
	Services []PendingService `json:"services"` // those whose version differs
	Same     []string         `json:"same"`     // run the same version in both
	// Differ in nothing that is known of their manifests, but have images that wtc doesn't know.
	SameManifests []string `json:"same_manifests"`
	// Run the same version of a chart in both, with images in its values that wtc
	// doesn't know.
	SameChart []string `json:"same_chart"`
	OnlyInTo  []string `json:"only_in_to"` // nothing to promote
}

// PendingService is one service's step from the version in To to the one in From.
type PendingService struct {
	Service string `json:"service"`
	Repo    string `json:"repo,omitempty"`
	Current string `json:"current,omitempty"` // version in To; "" = no deploy there is known
	Next    string `json:"next"`              // version in From
	Back    bool   `json:"back"`              // Next is the older one: the changes would be undone

	Changes []PendingChange `json:"changes"` // newest first
	Oldest  time.Time       `json:"-"`       // when the first of them was merged
	Total   int             `json:"total"`   // changes is cut at 100
	// How many of all changes bring database migrations, and how many might, because it
	// isn't known which files they touched.
	WithMigrations int    `json:"with_migrations"`
	FilesUnknown   int    `json:"files_unknown"`
	OtherCommits   int    `json:"other_commits"` // pushed in between, not known to belong to a change
	Complete       bool   `json:"complete"`      // false: there may be more changes than these
	CompareURL     string `json:"compare_url,omitempty"`

	Since        *time.Time    `json:"since,omitempty"`         // when Next reached From
	Alerts       []model.Event `json:"alerts"`                  // on the service in From since then
	FailedBuilds []model.Event `json:"failed_builds"`           // of Next, not followed by a good run
	FailedDeploy *model.Event  `json:"failed_deploy,omitempty"` // the last failed try to bring Next to To
	Notes        []string      `json:"notes,omitempty"`

	cut bool // retention deleted some of what was merged in between
}

// PendingChange is a merged pull request or, without those, a commit or build.
type PendingChange struct {
	Number string    `json:"number"` // "#212", "!5" or a short sha
	Title  string    `json:"title"`
	Actor  string    `json:"actor,omitempty"`
	TS     time.Time `json:"ts"`
	Ref    string    `json:"ref"`
	URL    string    `json:"url,omitempty"`
	Unsure bool      `json:"unsure,omitempty"` // it's in a repo with several services and names none

	Migrations []string `json:"migrations,omitempty"` // their names, sorted
}

// Aside is what to know about a change of a service beyond its title, or "".
func (c PendingChange) Aside(service string) string {
	var out []string
	switch n := len(c.Migrations); n {
	case 0:
	case 1:
		out = append(out, "migration "+c.Migrations[0])
	default:
		out = append(out, fmt.Sprintf("%d migrations, %s to %s", n, c.Migrations[0], c.Migrations[n-1]))
	}
	if c.Unsure {
		out = append(out, "may not affect "+service)
	}
	return strings.Join(out, ", ")
}

const pendingMaxChanges = 100

// SameManifestsText introduces PendingReport.SameManifests.
const SameManifestsText = "Nothing waits in the manifests of these, but their images aren't known"

// SameChartText introduces PendingReport.SameChart.
const SameChartText = "On the same chart version in both, with images that aren't known"

// mergedTitle is how the GitHub and GitLab sources title a merged change.
var mergedTitle = regexp.MustCompile(`^(?:PR (#\d+)|MR (!\d+)) merged: (.*)`)

// Pending works out which changes separate two environments, from the ledger alone:
// what was merged to the service's repo after the commit running in To, up to the
// one running in From.
func Pending(ctx context.Context, st *store.Store, tags *normalize.TagResolver, in PendingInput) (*PendingReport, error) {
	p := pending{ctx: ctx, st: st, tags: tags, in: in, deployed: set{}}
	r := &PendingReport{From: in.From, To: in.To, AsOf: in.At}
	if r.AsOf.IsZero() {
		r.AsOf = in.Now
	}

	// Unscoped, because telling services of one repo apart needs all of them.
	latest, err := st.LatestSucceededDeploys(ctx, []string{in.From, in.To}, in.At, store.AggScope{})
	if err != nil {
		return nil, err
	}
	next, current := map[string]model.Event{}, map[string]model.Event{}
	for _, d := range latest {
		p.deployed.add(d.Service)
		if d.Env == in.From {
			next[d.Service] = d
		} else {
			current[d.Service] = d
		}
	}
	return r, p.compare(r, next, current)
}

// compare fills in the services of a report from the deploys that run in one place and
// those that run in the other, or did before, by service.
func (p *pending) compare(r *PendingReport, next, current map[string]model.Event) error {
	in := p.in
	r.Services, r.Same, r.SameManifests, r.SameChart, r.OnlyInTo = []PendingService{}, []string{}, []string{}, []string{}, []string{}
	var services []string
	var running []model.Event
	for _, svc := range p.deployed.sorted() {
		n, promotable := next[svc]
		c, there := current[svc]
		if !anyIn(in.Scope.Services, []string{svc}) || !anyIn(in.Scope.Owners, []string{n.Owner, c.Owner}) {
			continue
		}
		services = append(services, svc)
		if promotable {
			running = append(running, n)
			if there {
				running = append(running, c)
			}
		}
	}
	if err := p.loadCommits(running); err != nil {
		return err
	}

	for _, svc := range services {
		n, promotable := next[svc]
		c, there := current[svc]
		if !promotable {
			r.OnlyInTo = append(r.OnlyInTo, svc)
			continue
		}
		to, from, err := p.commitsOf(n, c, there)
		if err != nil {
			return err
		}
		if there {
			switch same, basis := p.img.same(n, c); {
			case p.img.unsure(n, c):
				r.SameChart = append(r.SameChart, svc)
				continue
			case basis == BasisManifests && same:
				r.SameManifests = append(r.SameManifests, svc)
				continue
			case same || refsMatch(from.sha, to.sha) && !otherChart(n, c) && sameImages(n, c):
				r.Same = append(r.Same, svc)
				continue
			}
		}
		s, err := p.step(n, to, c, from, there)
		if err != nil {
			return err
		}
		if there && p.alike(n, c, &s) {
			r.SameManifests = append(r.SameManifests, svc)
			continue
		}
		if !in.ChangesOnly {
			if err := p.signals(&s, n); err != nil {
				return err
			}
		}
		r.Services = append(r.Services, s)
	}
	return nil
}

type pending struct {
	ctx      context.Context
	st       *store.Store
	tags     *normalize.TagResolver
	in       PendingInput
	deployed set // every service running in either env
	img      *images
	from     *origins
	// byShort holds what the ledger knows about a commit, by its short sha.
	byShort map[string][]model.Event
	kept    time.Time // there were more events before this, zero when there weren't
	few     bool      // only the deploys themselves matter

	repos map[string]*stretch // see window

	// What was applied where, see quiet.
	oldest     time.Time // the first commit that matters for that
	said       map[cluster]said
	quietAt    map[string]map[*node]bool // by the id of a deploy
	quietSince int                       // how many events were known then
	envs       set                       // that something was ever deployed to, nil until asked for
}

// commit is the app commit a version was built from.
type commit struct {
	sha    string // longest known form; "" = the version leads to none
	repo   string
	merged bool          // a merge or push of it is in the ledger
	at     time.Time     // when it was merged or, failing that, built; zero = unknown
	events []model.Event // its builds, merges and pushes
}

var commitKinds = []model.Kind{model.KindMerge, model.KindPush, model.KindBuild}

// loadCommits looks up the commits of all deploys together, because a lookup costs
// the same for one commit as for hundreds.
func (p *pending) loadCommits(deploys []model.Event) error {
	var err error
	if p.kept, err = p.st.CompleteSince(p.ctx); err != nil {
		return err
	}
	if p.few {
		p.img, err = imagesNear(p.ctx, p.st, deploys)
	} else {
		p.img, err = imagesFor(p.ctx, p.st, deploys, p.in.At)
	}
	if err != nil {
		return err
	}
	p.from = newOrigins(p.tags, p.img)
	var manifests []string
	for _, d := range deploys {
		if p.tags.Commit(d.Artifact, d.Service) == "" && hexRef.MatchString(d.Ref) {
			manifests = append(manifests, d.Ref)
		}
	}
	if err := p.load(manifests); err != nil {
		return err
	}
	p.said = map[cluster]said{}
	for _, d := range deploys {
		if d.Source != model.SourceFlux || !manifestsOnly(d) {
			continue
		}
		at := d.TS
		if n := p.from.line.commits[short(madeOf(d)[0])]; n != nil && len(n.told) > 0 {
			at = n.at
		}
		if p.oldest.IsZero() || at.Before(p.oldest) {
			p.oldest = at
		}
	}
	apps := make([]string, 0, len(deploys))
	for _, d := range deploys {
		apps = append(apps, p.from.version(d))
	}
	if err := p.load(apps); err != nil {
		return err
	}
	p.repos = map[string]*stretch{}
	for _, sha := range slices.Concat(manifests, apps) {
		n := p.from.line.commits[short(sha)]
		if n == nil || n.repo == "" || n.at.IsZero() {
			continue
		}
		if c := p.repos[n.repo]; c != nil {
			c.include(n.at)
		} else {
			p.repos[n.repo] = &stretch{since: n.at, until: n.at}
		}
	}
	return p.loadReleased(apps)
}

// releasedSteps is how many commits can lie between that which gives a version and the
// newest change in it.
const releasedSteps = 6

// loadReleased looks up what came before the commits that only give a version.
func (p *pending) loadReleased(apps []string) error {
	for range releasedSteps {
		var before []string
		for _, sha := range apps {
			if parent := p.beneath(sha); parent != "" {
				before = append(before, parent)
			}
		}
		if len(before) == 0 {
			break
		}
		if err := p.load(before); err != nil {
			return err
		}
		apps = before
	}
	return nil
}

// beneath returns the commit before one that brings no change itself, "" if it does.
func (p *pending) beneath(sha string) string {
	n := p.from.line.commits[short(sha)]
	if n == nil || len(n.parents) == 0 || !p.from.release(n) && !p.from.skipped(n) && !p.from.promotes(n) {
		return ""
	}
	return n.parents[0]
}

// load fills byShort for the refs it doesn't hold yet.
func (p *pending) load(refs []string) error {
	if p.byShort == nil {
		p.byShort = map[string][]model.Event{}
	}
	var missing []string
	for _, ref := range refs {
		if len(ref) < store.ShortRefLen {
			continue
		}
		key := ref[:store.ShortRefLen]
		if _, loaded := p.byShort[key]; !loaded {
			p.byShort[key] = nil
			missing = append(missing, key)
		}
	}
	events, err := p.st.EventsByShortRefs(p.ctx, missing, commitKinds)
	if err != nil {
		return err
	}
	for _, e := range events {
		key := e.Ref[:store.ShortRefLen]
		p.byShort[key] = append(p.byShort[key], e)
		p.from.learn(e)
	}
	return nil
}

// eventsOf returns the builds, merges and pushes of a commit, oldest first.
func (p *pending) eventsOf(ref string) ([]model.Event, error) {
	if len(ref) < store.ShortRefLen { // a tag pattern may allow fewer characters
		return p.st.EventsByRefPrefix(p.ctx, ref, commitKinds)
	}
	if err := p.load([]string{ref}); err != nil {
		return nil, err
	}
	var out []model.Event
	for _, e := range p.byShort[ref[:store.ShortRefLen]] {
		if refsMatch(e.Ref, ref) {
			out = append(out, e)
		}
	}
	return out, nil
}

// onlyChart reports whether two deploys run one image from other versions of a chart.
func (p *pending) onlyChart(a, b model.Event) bool {
	return otherChart(a, b) && p.img.tag(a) != "" && p.img.tag(a) == p.img.tag(b)
}

// onlyChartCommit reports whether two deploys differ in the commit of their chart, as far
// as anyone knows.
func (p *pending) onlyChartCommit(a, b model.Event) bool {
	return otherChartCommit(a, b) && p.img.tag(a) == p.img.tag(b)
}

// commitsOf returns the commits that lie between two versions: those of the app or,
// where only the chart differs, those of the chart or the manifests.
func (p *pending) commitsOf(next, current model.Event, there bool) (to, from commit, err error) {
	find := p.commitOf
	switch {
	case there && p.onlyChartCommit(next, current):
		find = func(d model.Event) (commit, error) {
			chart, _ := d.ChartFromGit()
			return p.commitAt(chart, "")
		}
	case there && p.onlyChart(next, current):
		find = func(d model.Event) (commit, error) { return p.commitAt(d.Ref, d.Repo) }
	}
	if to, err = find(next); err == nil && there {
		from, err = find(current)
	}
	return to, from, err
}

func (p *pending) commitOf(d model.Event) (commit, error) {
	return p.commitAt(p.from.version(d), d.Repo)
}

func (p *pending) commitAt(sha, repo string) (commit, error) {
	c := commit{sha: sha, repo: repo}
	if sha == "" {
		return c, nil
	}
	events, err := p.eventsOf(sha)
	if err != nil {
		return c, err
	}
	for _, e := range events { // oldest first
		if len(e.Ref) > len(c.sha) {
			c.sha = e.Ref
		}
		c.repo = cmp.Or(e.Repo, c.repo)
		if merged := e.Kind != model.KindBuild; c.at.IsZero() || merged && !c.merged {
			c.at, c.merged = e.TS, merged
		}
	}
	c.events = events
	return c, nil
}

// step says what lies between the version that is there and the next one.
func (p *pending) step(next model.Event, to commit, current model.Event, from commit, there bool) (PendingService, error) {
	s := PendingService{
		Service: next.Service, Repo: cmp.Or(to.repo, from.repo), Next: p.versionFrom(next, to),
		Changes: []PendingChange{}, Alerts: []model.Event{}, FailedBuilds: failedBuilds(to.events),
	}
	note := func(format string, args ...any) { s.Notes = append(s.Notes, fmt.Sprintf(format, args...)) }

	switch {
	case !there:
		note("no earlier deploy to %s is known", p.in.To)
	case to.sha == "" || from.sha == "":
		note("the versions don't lead to commits, so the changes between them are unknown")
	case s.Repo == "" || to.at.IsZero():
		note("the commit of %s isn't in the ledger, so the changes are unknown", s.Next)
	default:
		// A promotion is no content, unless nothing but the manifests is known.
		skip := func(n *node) bool { return n.setsTags() && !n.bringsMore() }
		switch {
		case p.onlyChartCommit(next, current):
		case manifestsOnly(next) && refsMatch(to.sha, madeOf(next)[0]):
			_, err := p.window(s.Repo, from.at, to.at) // all commits have to be known for that
			if err != nil {
				return s, err
			}
			older := current
			if to.at.Before(from.at) {
				older = next
			}
			if skip, err = p.elsewhere(next, current, older.Env); err != nil {
				return s, err
			}
		case p.img.tag(next) != "": // manifests get there by themselves, not with an image
			promotes := skip
			skip = func(n *node) bool { return promotes(n) || p.from.onlyManifests(n) }
		}
		if err := p.changes(&s, from, to, skip); err != nil {
			return s, err
		}
		s.Complete = !from.at.IsZero()
		if from.at.IsZero() {
			note("the commit running in %s isn't in the ledger, so this lists everything recorded up to %s", p.in.To, s.Next)
		} else if from.at.Before(p.kept) || to.at.Before(p.kept) {
			s.Complete, s.cut = false, true
			note("changes from before %s are deleted, so there may be more", p.kept.Local().Format("2006-01-02"))
		}
		if to.repo != "" && !to.merged && hasMerges(s.Changes) {
			note("%s was built from a commit that wasn't merged, perhaps on another branch", s.Next)
		}
	}
	if there {
		s.Current = p.versionFrom(current, from)
		switch {
		case s.Current == s.Next && !sameImages(next, current):
			s.Next, s.Current = apart(next, current)
		case p.onlyChartCommit(next, current) && p.img.tag(next) == "":
			note("these are the changes to the chart, the images aren't known")
		case p.onlyChart(next, current), p.onlyChartCommit(next, current):
			note("only the chart changes, the image is %s in both", s.Next)
			s.Current, s.Next = versionOf(current), versionOf(next)
		case otherChart(next, current) && p.img.tag(next) != "" && p.img.tag(current) != "":
			note("the chart changes as well, from %s to %s", chart(current), chart(next))
		}
		older, newer := from.sha, to.sha
		if s.Back {
			older, newer = newer, older
		}
		s.CompareURL = compareURL(s.Repo, older, newer, slices.Concat(to.events, from.events))
	}
	return s, nil
}

// changes fills in what was merged between two commits, whichever is older, but for those to
// skip.
func (p *pending) changes(s *PendingService, from, to commit, skip func(*node) bool) error {
	older, newer := from, to
	if s.Back = to.at.Before(from.at); s.Back {
		older, newer = to, from
	}
	window, err := p.window(s.Repo, older.at, newer.at)
	if err != nil {
		return err
	}
	line := p.from.line
	until, before := line.holds(newer.sha), line.holds(older.sha)
	between := func(n *node) bool {
		if n.repo != until.repo || until.repo != before.repo || until.upTo < 0 || before.upTo < 0 || n.pos < 0 && !n.other {
			return true // as far as anyone knows
		}
		return until.has(n) && !before.has(n)
	}

	shared := false // the repo holds other deployed services
	var merges, pushes, builds []model.Event
	for _, e := range slices.Backward(window) { // newest first
		if refsMatch(e.Ref, older.sha) || e.Ref == "" {
			continue
		}
		if n := line.commits[short(e.Ref)]; n != nil && len(n.told) > 0 && (!between(n) || p.from.noChange(n.sha) || skip(n)) {
			continue
		}
		if e.Service != "" && e.Service != s.Service && p.deployed[e.Service] {
			shared = true
			continue
		}
		switch {
		case e.Kind == model.KindMerge:
			merges = append(merges, e)
		case e.Kind == model.KindPush:
			pushes = append(pushes, e)
		case e.Kind == model.KindBuild && e.Status == model.StatusSucceeded:
			builds = append(builds, e)
		}
	}

	files := filesOf(slices.Concat(merges, pushes))
	seen, brought := set{}, set{}
	add := func(events []model.Event) {
		for _, e := range events {
			key := short(e.Ref)
			if seen[key] {
				continue
			}
			seen.add(key)
			c := changeFrom(e, shared)
			c.Migrations = p.in.Migrations.In(files[key].paths)
			for _, m := range c.Migrations {
				brought.add(m)
			}
			switch {
			case len(c.Migrations) > 0:
				s.WithMigrations++
			case !files[key].all:
				s.FilesUnknown++
			}
			s.Changes = append(s.Changes, c)
		}
	}
	switch {
	case len(merges) > 0:
		add(merges)
		for _, e := range pushes {
			switch key := short(e.Ref); {
			case seen[key]:
			case refsMatch(e.Ref, newer.sha): // nobody merged it
				add([]model.Event{e})
			case slices.ContainsFunc(p.in.Migrations.In(files[key].paths), func(m string) bool { return !brought[m] }):
				add([]model.Event{e}) // no pull request has it
			default:
				s.OtherCommits++
			}
		}
		slices.SortStableFunc(s.Changes, func(a, b PendingChange) int { return b.TS.Compare(a.TS) })
	case len(pushes) > 0:
		add(pushes)
	default:
		add(builds)
	}
	if s.Total = len(s.Changes); s.Total > 0 {
		s.Oldest = slices.MinFunc(s.Changes, func(a, b PendingChange) int { return a.TS.Compare(b.TS) }).TS
	}
	s.Changes = s.Changes[:min(s.Total, pendingMaxChanges)]
	return nil
}

// stretch is what was built, merged and pushed in a repo in a while, oldest first.
type stretch struct {
	since, until time.Time
	events       []model.Event
}

func (c *stretch) include(at time.Time) {
	if at.Before(c.since) {
		c.since = at
	}
	if at.After(c.until) {
		c.until = at
	}
}

// window returns the commits of a repo from one moment to another. Services that share a repo
// mostly need the same ones, so those of all deploys are read together.
func (p *pending) window(repo string, since, until time.Time) ([]model.Event, error) {
	if until.Before(since) {
		since, until = until, since
	}
	c := p.repos[repo]
	if c == nil {
		c = &stretch{since: since, until: until}
		p.repos[repo] = c
	}
	if c.events == nil || since.Before(c.since) || until.After(c.until) {
		c.include(since)
		c.include(until)
		var err error
		if c.events, err = p.st.RepoEventsInWindow(p.ctx, repo, c.since, c.until, commitKinds); err != nil {
			return nil, err
		}
		for _, e := range c.events {
			p.from.learn(e)
		}
	}
	from := sort.Search(len(c.events), func(i int) bool { return !c.events[i].TS.Before(since) })
	to := sort.Search(len(c.events), func(i int) bool { return c.events[i].TS.After(until) })
	return c.events[from:max(from, to)], nil
}

// touched are the files that a commit is known to have changed.
type touched struct {
	paths []string
	all   bool
}

// filesOf goes by short shas, because a pull request and the push of its merge are one
// commit and can know different things about it.
func filesOf(commits []model.Event) map[string]touched {
	out := map[string]touched{}
	for _, e := range commits {
		paths, all := changedFiles(e)
		if len(paths) == 0 {
			continue
		}
		t := out[short(e.Ref)]
		t.paths, t.all = append(t.paths, paths...), t.all || all
		out[short(e.Ref)] = t
	}
	return out
}

// changedFiles are those that a source named. all is false when there are more.
func changedFiles(e model.Event) (paths []string, all bool) {
	if e.Facts == "" { // came through /ingest/generic
		var said struct {
			Files []string `json:"files"`
		}
		_ = json.Unmarshal([]byte(e.Payload), &said) // others may use the word for something else
		return said.Files, true
	}
	facts, _, err := normalize.DecodeFactsRecord(e.Facts)
	return facts.Paths, err == nil && !facts.PathsTruncated
}

func changeFrom(e model.Event, shared bool) PendingChange {
	c := PendingChange{
		Number: short(e.Ref), Title: firstLine(e.Title), Actor: e.Actor, TS: e.TS, Ref: e.Ref, URL: e.URL,
		Unsure: shared && e.Service == "",
	}
	if m := mergedTitle.FindStringSubmatch(c.Title); m != nil {
		c.Number, c.Title = m[1]+m[2], m[3]
	}
	return c
}

func hasMerges(changes []PendingChange) bool {
	return slices.ContainsFunc(changes, func(c PendingChange) bool { return strings.ContainsAny(c.Number, "#!") })
}

// signals adds how the next version has done so far.
func (p *pending) signals(s *PendingService, next model.Event) error {
	deploys, _, err := p.st.ListEvents(p.ctx, store.Filter{
		Kinds: deployKinds, Statuses: []string{string(model.StatusSucceeded)},
		Envs: []string{p.in.From}, Services: []string{s.Service}, Until: p.in.At, Limit: quietDeploys,
	})
	if err != nil {
		return err
	}
	since := next.TS
	set := p.img.of(next).since
	for _, d := range deploys {
		if !set.IsZero() {
			if d.TS.Before(set) {
				break
			}
		} else if d.ID != next.ID && !sameVersion(d, next) {
			break
		}
		since = d.TS
	}
	s.Since = &since

	alerts, _, err := p.st.ListEvents(p.ctx, store.Filter{
		Kinds: []string{string(model.KindAlert)}, Envs: []string{p.in.From}, Services: []string{s.Service},
		Since: since, Until: p.in.At,
	})
	if err != nil {
		return err
	}
	for _, a := range alerts {
		if !a.Began().Before(since) {
			s.Alerts = append(s.Alerts, *withoutBody(a))
		}
	}

	tries, _, err := p.st.ListEvents(p.ctx, store.Filter{
		Kinds: []string{string(model.KindDeploy)}, Statuses: []string{string(model.StatusFailed)},
		Envs: []string{p.in.To}, Services: []string{s.Service}, Until: p.in.At, Limit: quietDeploys,
	})
	if err != nil {
		return err
	}
	for _, d := range tries {
		if sameVersion(d, next) {
			s.FailedDeploy = withoutBody(d)
			break
		}
	}
	return nil
}

// failedBuilds are the workflows whose latest run of a commit failed. events are
// oldest first.
func failedBuilds(events []model.Event) []model.Event {
	last := map[workflow]model.Event{}
	for _, e := range events {
		if e.Kind == model.KindBuild {
			last[workflow{e.Repo, e.Service, workflowName(e.Title)}] = e
		}
	}
	out := []model.Event{}
	for _, e := range events {
		if e.Kind == model.KindBuild && e.Status == model.StatusFailed && last[workflow{e.Repo, e.Service, workflowName(e.Title)}].ID == e.ID {
			out = append(out, *withoutBody(e))
		}
	}
	return out
}

// versionFrom names a version by its image tag, or else its app commit.
func (p *pending) versionFrom(d model.Event, c commit) string {
	if tag := p.img.tag(d); tag != "" {
		return tag
	}
	if d.Artifact == "" && c.sha != "" {
		return short(c.sha)
	}
	return versionOf(d)
}

// compareURL points to the host's own comparison of two commits, found from the
// address of anything in the same repo.
func compareURL(repo, a, b string, events []model.Event) string {
	if repo == "" || a == "" || b == "" {
		return ""
	}
	for _, e := range events {
		base, rest, ok := strings.Cut(e.URL, "/"+repo+"/")
		if !ok || e.Repo != repo || !strings.HasPrefix(base, "http") {
			continue
		}
		base += "/" + repo
		switch page, _, _ := strings.Cut(rest, "/"); page {
		case "-": // GitLab
			return base + "/-/compare/" + a + "..." + b
		case "pull", "commit", "actions": // GitHub
			return base + "/compare/" + a + "..." + b
		}
	}
	return ""
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

// Total counts the changes of every service. atLeast is true when there may be more.
func (r *PendingReport) Total() (n int, atLeast bool) {
	for _, s := range r.Services {
		n += s.Total
		atLeast = atLeast || !s.Complete
	}
	return n, atLeast
}

// Headline sums a report up: "staging to prod: 4 changes in 2 services".
func (r *PendingReport) Headline() string {
	n, atLeast := r.Total()
	if len(r.Services) == 0 {
		known := ""
		if len(r.SameManifests)+len(r.SameChart) > 0 {
			known = " that wtc knows of"
		}
		return fmt.Sprintf("%s to %s: nothing to promote%s", r.From, r.To, known)
	}
	if n == 0 && atLeast {
		return fmt.Sprintf("%s to %s: %s, with changes that aren't known", r.From, r.To, count(len(r.Services), "service"))
	}
	least := ""
	if atLeast {
		least = "at least "
	}
	with := 0
	for _, s := range r.Services {
		with += s.WithMigrations
	}
	migrations := ""
	switch with {
	case 0:
	case 1:
		migrations = ", 1 with a migration"
	default:
		migrations = fmt.Sprintf(", %d with migrations", with)
	}
	return fmt.Sprintf("%s to %s: %s%s in %s%s", r.From, r.To, least, count(n, "change"), count(len(r.Services), "service"), migrations)
}

// Unchecked says that some changes may bring migrations without being marked, or "".
func (r *PendingReport) Unchecked() string {
	n := 0
	for _, s := range r.Services {
		n += s.FilesUnknown
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("The files of %s aren't known, so migrations in them aren't marked", count(n, "change"))
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// Remarks are the lines under a service's changes: what is missing from the list,
// and how the version has done so far.
func (r *PendingReport) Remarks(s PendingService) []string {
	var out []string
	if cut := s.Total - len(s.Changes); cut > 0 {
		out = append(out, fmt.Sprintf("%d more", cut))
	}
	if s.OtherCommits > 0 {
		out = append(out, count(s.OtherCommits, "other commit")+" in between, which may belong to these")
	}
	if s.Back {
		but := ""
		if s.WithMigrations > 0 {
			but = ", but not the migrations that have run"
		}
		out = append(out, fmt.Sprintf("Goes back: %s runs an older version than %s, so this would undo these changes%s", r.From, r.To, but))
	}
	for _, a := range s.Alerts {
		state := "still firing"
		if a.Status == model.StatusSucceeded {
			state = "over now"
			if a.DurationMS != nil {
				state = "lasted " + model.Span(time.Duration(*a.DurationMS)*time.Millisecond)
			}
		}
		out = append(out, fmt.Sprintf("Alert in %s since: %s, %s", r.From, firstLine(a.Title), state))
	}
	for _, b := range s.FailedBuilds {
		out = append(out, "Failed build: "+firstLine(b.Title))
	}
	if d := s.FailedDeploy; d != nil {
		out = append(out, fmt.Sprintf("The last try to bring it to %s failed %s ago", r.To, model.Span(r.AsOf.Sub(d.TS))))
	}
	for _, n := range s.Notes {
		out = append(out, strings.ToUpper(n[:1])+n[1:])
	}
	return out
}

// Age says how long the next version has been in From.
func (r *PendingReport) Age(s PendingService) string {
	if s.Since == nil {
		return ""
	}
	return fmt.Sprintf("in %s for %s", r.From, model.Span(r.AsOf.Sub(*s.Since)))
}

// markdownText keeps other people's text from formatting the document or, by
// "@name", from notifying someone.
var markdownText = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`, "<", "&lt;", "@", "@\u200b")

// Markdown renders the report for a pull request.
func (r *PendingReport) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "### %s\n", r.Headline())
	for _, s := range r.Services {
		fmt.Fprintf(&b, "\n**%s** ", markdownText.Replace(s.Service))
		if s.Current != "" {
			fmt.Fprintf(&b, "`%s` → ", s.Current)
		}
		fmt.Fprintf(&b, "`%s`, %s", s.Next, r.Age(s))
		if s.CompareURL != "" {
			fmt.Fprintf(&b, " ([compare](%s))", s.CompareURL)
		}
		b.WriteString("\n\n")
		for _, c := range s.Changes {
			ref := c.Number
			if c.URL != "" {
				ref = fmt.Sprintf("[%s](%s)", c.Number, c.URL)
			}
			fmt.Fprintf(&b, "- %s %s", ref, markdownText.Replace(c.Title))
			if c.Actor != "" {
				fmt.Fprintf(&b, " (%s)", markdownText.Replace(c.Actor))
			}
			aside := markdownText.Replace(c.Aside(s.Service))
			switch {
			case len(c.Migrations) > 0:
				fmt.Fprintf(&b, ", **%s**", aside)
			case aside != "":
				b.WriteString(", " + aside)
			}
			b.WriteString("\n")
		}
		for _, line := range r.Remarks(s) {
			fmt.Fprintf(&b, "- %s\n", markdownText.Replace(line))
		}
	}
	if len(r.Same) > 0 {
		fmt.Fprintf(&b, "\nThe same in both: %s.\n", markdownText.Replace(strings.Join(r.Same, ", ")))
	}
	if len(r.SameManifests) > 0 {
		fmt.Fprintf(&b, "\n%s: %s.\n", SameManifestsText, markdownText.Replace(strings.Join(r.SameManifests, ", ")))
	}
	if len(r.SameChart) > 0 {
		fmt.Fprintf(&b, "\n%s: %s.\n", SameChartText, markdownText.Replace(strings.Join(r.SameChart, ", ")))
	}
	if len(r.OnlyInTo) > 0 {
		fmt.Fprintf(&b, "\nNot in %s: %s.\n", r.From, markdownText.Replace(strings.Join(r.OnlyInTo, ", ")))
	}
	if unchecked := r.Unchecked(); unchecked != "" {
		fmt.Fprintf(&b, "\n%s.\n", unchecked)
	}
	return b.String()
}
