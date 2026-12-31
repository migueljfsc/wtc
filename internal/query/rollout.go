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
// its clusters.
func LinkDeploys(ctx context.Context, st *store.Store, tags *normalize.TagResolver, events []model.Event) error {
	type step struct {
		of   int // index of the merge
		part model.Event
	}
	var steps []step
	var spans []store.Span
	for i, e := range events {
		if e.Kind != model.KindMerge && e.Kind != model.KindPush {
			continue
		}
		for _, part := range placesChanged(e) {
			steps = append(steps, step{i, part})
			spans = append(spans, store.Span{
				Env: part.Env, Service: part.Service, From: e.TS.Add(-arrivalLeeway), To: e.TS.Add(rolloutWithin),
			})
		}
	}
	deploys, err := st.DeploysIn(ctx, spans)
	if err != nil {
		return err
	}
	missing := map[int]bool{}
	for _, s := range steps {
		e, sets, clusters := &events[s.of], bumpedTags(s.part.Payload), set{}
		for _, d := range deploys {
			if d.Env == s.part.Env && d.Service == s.part.Service && !clusters[d.Cluster] &&
				!d.TS.Before(e.TS.Add(-arrivalLeeway)) && carries(tags, d, e.Ref, sets) {
				clusters[d.Cluster] = true
				e.Deploys = append(e.Deploys, d.ID)
			}
		}
		if len(clusters) == 0 {
			missing[s.of] = true
		}
	}
	for i := range missing {
		events[i].Deploys = nil
	}
	return nil
}

// placesChanged splits up a merge or push by the environment and service that it changes.
// It returns none if one of them is unknown, as for a change to an application.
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
	if slices.ContainsFunc(parts, func(p model.Event) bool { return p.Env == "" || p.Service == "" }) {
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
