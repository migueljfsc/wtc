package query

import (
	"slices"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// origins tells which commit a deploy brought. Every view asks it, so that no two of them
// can contradict each other.
type origins struct {
	tags *normalize.TagResolver
	img  *images

	brings map[string][]promotion // by the short sha of a merge or push that sets tags
	known  set                    // short shas of commits that somebody told of
	bumps  set                    // those that bring another commit, and are no change of their own
}

func newOrigins(tags *normalize.TagResolver, img *images) *origins {
	return &origins{tags, img, map[string][]promotion{}, set{}, set{}}
}

// learn takes in a build, merge or push, and reports whether it brings another commit.
func (o *origins) learn(e model.Event) bool {
	if e.Ref == "" {
		return false
	}
	at := short(e.Ref)
	o.known.add(at)
	promotions := promotionsOf(e, o.tags)
	o.brings[at] = append(o.brings[at], promotions...)
	other := slices.ContainsFunc(promotions, func(p promotion) bool { return p.sha != "" })
	if other {
		o.bumps.add(at)
	}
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
