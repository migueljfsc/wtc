package query

import (
	"cmp"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// lineage is how the commits of each repo follow on one another. It tells what else a
// version holds than the commit that it was built from.
type lineage struct {
	commits map[string]*node // by short sha
	repos   map[string]*line
	held    map[string]*holding // by short sha
}

// line is the default branch of a repo.
type line struct {
	nodes []*node
	came  [][]*node // what each of its commits brought, oldest first; nil until asked for
}

type node struct {
	sha     string // short
	repo    string
	at      time.Time
	parents []string // short shas
	other   bool     // merged or pushed to another branch than the default one
	pos     int      // the commit of the line that brought it, -1 if none did
	own     bool     // it is that commit

	told     []model.Event // the merges and pushes
	builds   []model.Event
	services set // that these are about
	touched  *touched
	places   *set // see envs
}

func (n *node) isMerge() bool {
	return slices.ContainsFunc(n.told, func(e model.Event) bool { return e.Kind == model.KindMerge })
}

// files are those that the commit changed.
func (n *node) files() touched {
	if n.touched == nil {
		files := filesOf(n.told)[n.sha]
		n.touched = &files
	}
	return *n.touched
}

func (n *node) setsTags() bool {
	return slices.ContainsFunc(n.told, func(e model.Event) bool { return len(bumpedTags(e.Payload)) > 0 })
}

// bringsMore reports whether a commit that sets image tags is known to change something else
// as well. The version of a chart goes up with its images.
func (n *node) bringsMore() bool {
	files := n.files()
	if !files.all {
		return false
	}
	set := set{}
	for _, e := range n.told {
		for _, c := range e.ImageBumps() {
			set.add(c.File)
		}
	}
	return slices.ContainsFunc(files.paths, func(f string) bool {
		return !set[f] && path.Ext(f) != ".md" && !strings.HasPrefix(path.Base(f), "Chart.")
	})
}

func newLineage() *lineage {
	return &lineage{map[string]*node{}, map[string]*line{}, map[string]*holding{}}
}

// learn takes in a build, merge or push.
func (l *lineage) learn(e model.Event) {
	if !hexRef.MatchString(e.Ref) {
		return
	}
	n := l.commits[short(e.Ref)]
	if n == nil {
		n = &node{sha: short(e.Ref), pos: -1, services: set{}}
		l.commits[n.sha] = n
	}
	for _, s := range e.Services() {
		n.services.add(s)
	}
	if n.repo == "" && e.Repo != "" {
		n.repo = e.Repo
		if len(n.told) > 0 {
			l.join(n)
		}
	}
	if e.Kind == model.KindBuild {
		n.builds = append(n.builds, e)
		return
	}
	n.told, n.touched, n.places = append(n.told, e), nil, nil
	if len(n.told) == 1 || e.TS.Before(n.at) {
		n.at = e.TS
	}
	if e.Facts != "" {
		if facts, _, err := normalize.DecodeFactsRecord(e.Facts); err == nil {
			n.other = facts.OtherBranch
			if len(facts.Parents) > 0 {
				n.parents = nil
			}
			for _, p := range facts.Parents {
				n.parents = append(n.parents, short(p))
			}
		}
	}
	if n.repo == "" {
		return
	}
	if len(n.told) == 1 {
		l.join(n)
	}
	l.repos[n.repo].came = nil
	clear(l.held)
}

func (l *lineage) join(n *node) {
	r := l.repos[n.repo]
	if r == nil {
		r = &line{}
		l.repos[n.repo] = r
	}
	r.nodes = append(r.nodes, n)
}

// of returns the line of a repo, in order. It goes back from the latest commit by the first
// parent of each. Where that isn't known, the next is the one that was made before it.
func (l *lineage) of(repo string) *line {
	r := l.repos[repo]
	if r == nil || r.came != nil {
		return r
	}
	latest := slices.Clone(r.nodes)
	slices.SortStableFunc(latest, func(a, b *node) int { return b.at.Compare(a.at) })
	parent := map[string]bool{}
	for _, n := range latest {
		n.pos, n.own = -1, false
		for _, p := range n.parents {
			parent[p] = parent[p] || !n.other // a branch can begin at the latest commit
		}
	}

	var main []*node
	with := map[*node]*node{} // what brought each
	next := func() *node {
		for len(latest) > 0 {
			n := latest[0]
			latest = latest[1:]
			if with[n] == nil && !n.other && !parent[n.sha] && (len(main) == 0 || !n.at.After(main[len(main)-1].at)) {
				return n
			}
		}
		return nil
	}
	for n := next(); n != nil; n = next() {
		from := len(main)
		for n != nil && n.repo == repo && with[n] == nil {
			with[n] = n
			main = append(main, n)
			if len(n.parents) == 0 {
				break
			}
			n = l.commits[n.parents[0]]
		}
		for _, m := range slices.Backward(main[from:]) { // the first that has a commit brought it
			l.bring(m, with)
		}
	}

	r.came = make([][]*node, len(main))
	for i, m := range main {
		m.pos, m.own = len(main)-1-i, true
	}
	for n, m := range with {
		n.pos = m.pos
		r.came[m.pos] = append(r.came[m.pos], n)
	}
	for _, came := range r.came {
		slices.SortFunc(came, func(a, b *node) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.sha, b.sha)) })
	}
	return r
}

// bring notes what came with a merge from its other parents.
func (l *lineage) bring(m *node, with map[*node]*node) {
	if len(m.parents) < 2 {
		return
	}
	for open := slices.Clone(m.parents[1:]); len(open) > 0; {
		n := l.commits[open[len(open)-1]]
		open = open[:len(open)-1]
		if n != nil && len(n.told) > 0 && n.repo == m.repo && with[n] == nil {
			with[n] = m
			open = append(open, n.parents...)
		}
	}
}

// holding is what a version has in it: the line of its repo up to a commit, and others.
type holding struct {
	repo string
	upTo int // -1 when it isn't known what came before it
	more map[*node]bool
}

func (h *holding) has(n *node) bool {
	return h.more[n] || n.pos >= 0 && n.pos <= h.upTo && n.repo == h.repo
}

// holds tells what a commit has in it.
func (l *lineage) holds(sha string) *holding {
	sha = short(sha)
	h := l.held[sha]
	if h != nil {
		return h
	}
	h = &holding{upTo: -1, more: map[*node]bool{}}
	n := l.commits[sha]
	if n != nil && n.repo != "" {
		h.repo = n.repo
		l.of(n.repo)
	}
	for open := []*node{n}; len(open) > 0; {
		n, open = open[len(open)-1], open[:len(open)-1]
		if n == nil || h.more[n] || len(n.told) == 0 && n.sha != sha {
			continue
		}
		if n.own && n.repo == h.repo {
			h.upTo = max(h.upTo, n.pos)
			continue
		}
		h.more[n] = true
		for _, p := range n.parents {
			open = append(open, l.commits[p])
		}
	}
	l.held[sha] = h
	return h
}

// within reports whether a commit is the same as another, or known to be in it.
func (l *lineage) within(sha, of string) bool {
	n := l.commits[short(sha)]
	return sha == of || n != nil && of != "" && l.holds(of).has(n)
}

// lacks reports whether a commit is known not to be in another.
func (l *lineage) lacks(sha, of string) bool {
	n, h := l.commits[short(sha)], l.holds(of)
	return n != nil && n.pos >= 0 && h.upTo >= 0 && h.repo == n.repo && !h.has(n)
}
