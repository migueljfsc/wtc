package query

import (
	"context"
	"slices"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// rolloutWithin is how long after a merge its deploy still counts as a part of it.
const rolloutWithin = 24 * time.Hour

// LinkDeploys fills in what the merges and pushes among the events led to: the first
// deploy that brought them to each environment and service that they change, on each of
// its clusters. What Flux or Argo CD applies can have another name than the service whose
// files were changed, but it names the commit.
func LinkDeploys(ctx context.Context, st *store.Store, tags *normalize.TagResolver, events []model.Event) error {
	type step struct {
		of   int // index of the merge
		part model.Event
	}
	var steps []step
	var spans []store.Span
	commits := set{}
	for i, e := range events {
		if e.Kind != model.KindMerge && e.Kind != model.KindPush {
			continue
		}
		for _, part := range placesChanged(e) {
			steps = append(steps, step{i, part})
			if part.Service != "" {
				spans = append(spans, store.Span{
					Env: part.Env, Service: part.Service, From: e.TS.Add(-arrivalLeeway), To: e.TS.Add(rolloutWithin),
				})
			}
			if hexRef.MatchString(e.Ref) {
				commits.add(short(e.Ref))
			}
		}
	}
	deploys, err := st.DeploysIn(ctx, spans)
	if err != nil {
		return err
	}
	applied, err := st.EventsByShortRefs(ctx, commits.sorted(), model.DeployKinds)
	if err != nil {
		return err
	}
	missing := map[int]bool{}
	for _, s := range steps {
		e, sets, found := &events[s.of], bumpedTags(s.part.Payload), map[target]bool{}
		link := func(among []model.Event, is func(model.Event) bool) {
			for _, d := range among {
				at := target{d.Env, d.Cluster, d.Service}
				if d.Env != s.part.Env || found[at] || d.TS.Before(e.TS.Add(-arrivalLeeway)) || d.TS.After(e.TS.Add(rolloutWithin)) || !is(d) {
					continue
				}
				found[at] = true
				if !slices.Contains(e.Deploys, d.ID) {
					e.Deploys = append(e.Deploys, d.ID)
				}
			}
		}
		link(deploys, func(d model.Event) bool { return d.Service == s.part.Service && carries(tags, d, e.Ref, sets) })
		if len(found) == 0 && len(sets) == 0 { // the image has to get there, too
			link(applied, func(d model.Event) bool { return manifestsOnly(d) && refsMatch(d.Ref, e.Ref) })
		}
		if len(found) == 0 {
			missing[s.of] = true
		}
	}
	for i := range missing {
		events[i].Deploys = nil
	}
	return nil
}

// placesChanged splits up a merge or push by the environment and service that it changes.
// It returns none if an environment is unknown, as for a change to an application.
func placesChanged(e model.Event) []model.Event {
	parts := byPlace(e)
	if len(e.Places) > 0 && len(bumpedTags(e.Payload)) == 0 {
		parts = nil
		seen := map[place]bool{}
		for _, p := range e.Everywhere() {
			if at := (place{p.Service, p.Env}); !seen[at] {
				seen[at] = true
				part := e
				part.Env, part.Service = p.Env, p.Service
				parts = append(parts, part)
			}
		}
	}
	if slices.ContainsFunc(parts, func(p model.Event) bool { return p.Env == "" }) {
		return nil
	}
	return parts
}

// carries reports whether a deploy brought a commit of the manifests, or one of the image
// tags that it sets.
func carries(tags *normalize.TagResolver, d model.Event, commit string, sets []string) bool {
	return refsMatch(d.Ref, commit) || d.Artifact != "" && slices.ContainsFunc(sets, func(tag string) bool {
		return versionOf(d) == tag || sameTag(d.Artifact, tag) || refsMatch(tags.Commit(d.Artifact, d.Service), tags.Commit(tag, d.Service))
	})
}
