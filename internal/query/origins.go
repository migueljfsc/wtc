package query

import (
	"path"
	"slices"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// origins tells which commit a deploy brought. Every view asks it, so that no two of them
// can contradict each other.
type origins struct {
	tags *normalize.TagResolver
	img  *images
	line *lineage

	brings map[string][]promotion // by the short sha of a merge or push that sets tags
	known  set                    // short shas of commits that somebody told of
	bumps  set                    // those that bring another commit
	itself set                    // those that were deployed by themselves
	heard  map[string]bool        // by the id of an event, whether it brings another commit

	nothing   map[string]bool // whether a commit is no change of its own, by its short sha
	manifests map[string]set  // by repo, the directories that it sets image tags in
}

func newOrigins(tags *normalize.TagResolver, img *images) *origins {
	return &origins{
		tags: tags, img: img, line: newLineage(), brings: map[string][]promotion{}, known: set{}, bumps: set{}, itself: set{},
		heard: map[string]bool{}, nothing: map[string]bool{}, manifests: map[string]set{},
	}
}

// learn takes in a build, merge or push, and reports whether it brings another commit.
func (o *origins) learn(e model.Event) bool {
	if other, known := o.heard[e.ID]; known || e.Ref == "" {
		return other
	}
	clear(o.nothing)
	delete(o.manifests, e.Repo)
	at := short(e.Ref)
	o.known.add(at)
	o.line.learn(e)
	for _, part := range byPlace(e) {
		o.known.add(short(intentSha(part, o.tags)))
	}
	promotions := promotionsOf(e, o.tags)
	o.brings[at] = append(o.brings[at], promotions...)
	other := slices.ContainsFunc(promotions, func(p promotion) bool { return p.sha != "" })
	if other {
		o.bumps.add(at)
	}
	o.heard[e.ID] = other
	return other
}

// app is the commit of the application that a deploy runs: what its image says, or what
// the merge of its manifests set. It is "" when that can't be told.
func (o *origins) app(d model.Event) string {
	sha := o.img.appSha(o.tags, d)
	if sha != "" || o.img.tag(d) != "" || d.Artifact != "" && chart(d) == "" {
		return sha // an image is known, even if its name holds no commit
	}
	return promotedSha(o.brings[short(d.Ref)], d)
}

// of is the change that a deploy belongs to: the commit of the application or, without
// one, the deployed commit itself.
func (o *origins) of(d model.Event) string {
	if sha := o.app(d); sha != "" {
		return sha
	}
	if at := short(d.Ref); hexRef.MatchString(d.Ref) && o.known[at] && !o.bumps[at] {
		return d.Ref
	}
	return ""
}

// version is of for whoever compares deploys. One commit can hold another image for every
// environment, so it says nothing about a deploy whose image is known.
func (o *origins) version(d model.Event) string {
	if o.img.tag(d) != "" {
		return o.app(d)
	}
	return o.of(d)
}

// noChange reports whether a commit is no change of its own: it promotes one, gives them a
// version, isn't meant to be built, or came with a pull request.
func (o *origins) noChange(sha string) bool {
	none, known := o.nothing[sha]
	if n := o.line.commits[sha]; !known && n != nil && len(n.told) > 0 {
		none = o.promotes(n) || o.isPart(n) || o.releases(n) || o.skipped(n)
		o.nothing[sha] = none
	}
	return none
}

// promotes reports whether a commit brings another one and nothing else.
func (o *origins) promotes(n *node) bool {
	return o.bumps[n.sha] && !o.itself[n.sha] && !n.bringsMore()
}

// isPart reports whether a commit was merged with a pull request.
func (o *origins) isPart(n *node) bool {
	if n.repo == "" {
		return false
	}
	came := o.line.of(n.repo).came
	return n.pos >= 0 && !n.own && slices.ContainsFunc(came[n.pos], func(m *node) bool { return m.own && m.isMerge() })
}

// releases reports whether a commit only gives a version to others. When none are known, it
// is the best there is, and nobody may miss it when it can't be built.
func (o *origins) releases(n *node) bool {
	if !o.release(n) || n.repo == "" || len(failedBuilds(n.builds)) > 0 {
		return false
	}
	came := o.line.of(n.repo).came
	return slices.ContainsFunc(came[:n.pos+1], func(came []*node) bool {
		return slices.ContainsFunc(came, func(m *node) bool {
			return !o.bumps[m.sha] && !o.release(m) && !o.skipped(m)
		})
	})
}

// skipsCI are the marks that keep a commit from being built.
var skipsCI = []string{"[skip ci]", "[ci skip]", "[no ci]", "[skip actions]", "[actions skip]"}

func (o *origins) skipped(n *node) bool {
	return !n.isMerge() && len(n.builds) == 0 && !o.itself[n.sha] && slices.ContainsFunc(n.told, func(e model.Event) bool {
		return slices.ContainsFunc(skipsCI, func(mark string) bool { return strings.Contains(e.Title, mark) })
	})
}

// release reports whether a commit gives a version to what was merged before it: a git tag
// with that version leads there, and its title says so, too.
func (o *origins) release(n *node) bool {
	return slices.ContainsFunc(o.tags.Versions(n.sha), func(version string) bool {
		return slices.ContainsFunc(n.told, func(e model.Event) bool { return strings.Contains(e.Title, version) })
	})
}

// settings are the endings of files that hold no code.
var settings = []string{".yaml", ".yml", ".json", ".toml", ".env", ".properties", ".tpl"}

// onlyManifests reports whether a commit is known to have changed nothing else.
func (o *origins) onlyManifests(n *node) bool {
	files, some := n.files(), false
	for _, f := range files.paths {
		switch {
		case o.isManifest(n.repo, f):
			some = true
		case path.Ext(f) != ".md":
			return false
		}
	}
	return some && files.all
}

// isManifest reports whether a file lies where its repo sets image tags, or holds settings
// next to that.
func (o *origins) isManifest(repo, file string) bool {
	sets := slices.Contains(settings, path.Ext(file))
	for dir := range o.manifestsOf(repo) {
		top, _, _ := strings.Cut(dir, "/")
		if dir == "." && sets && path.Dir(file) == dir || dir != "." && (strings.HasPrefix(file, dir+"/") || sets && strings.HasPrefix(file, top+"/")) {
			return true
		}
	}
	return false
}

// manifestsMax bounds how many of a repo's earlier changes to image tags are looked at.
const manifestsMax = 30

// manifestsOf are the directories that a repo set image tags in.
func (o *origins) manifestsOf(repo string) set {
	dirs, ok := o.manifests[repo]
	if ok {
		return dirs
	}
	dirs = set{}
	note := func(e model.Event) {
		for _, c := range e.ImageBumps() {
			if c.File != "" {
				dirs.add(path.Dir(c.File))
			}
		}
	}
	if r := o.line.repos[repo]; r != nil {
		for _, n := range r.nodes {
			for _, e := range n.told {
				note(e)
			}
		}
	}
	if o.img != nil {
		seen := 0
		for _, parts := range slices.Backward(o.img.bumps) {
			if e := parts[0].event; e.Repo == repo && seen < manifestsMax {
				note(*e)
				seen++
			}
		}
	}
	o.manifests[repo] = dirs
	return dirs
}
