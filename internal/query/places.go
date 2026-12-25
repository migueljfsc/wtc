package query

import (
	"encoding/json"
	"strings"

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// bumped are the image tags that a merge or push sets in one place. One pull request
// can change several environments and services.
type bumped struct {
	event *model.Event
	place place
	sure  bool // the place comes from the changed files, not from the event
	tags  []enrich.ImageBump
	read  bool // tags are filled
}

// changes are the tags set there, read when they are first asked for.
func (b *bumped) changes() []enrich.ImageBump {
	if !b.read {
		b.tags, b.read = enrich.Recorded(b.event), true
	}
	return b.tags
}

// hasPlaces reports whether a payload says where each of its tags belongs, without
// decoding it.
func hasPlaces(e *model.Event) bool { return strings.Contains(e.Payload, `"env":`) }

// bumpedPlaces splits up what a merge or push sets. Events from before the rules looked
// at each file, and those of Flux image automation, have the place of the event.
func bumpedPlaces(e *model.Event) []*bumped {
	whole := []*bumped{{event: e, place: place{e.Service, e.Env}}}
	if !hasPlaces(e) {
		return whole
	}
	changes := enrich.Recorded(e)
	if len(changes) == 0 {
		return whole
	}
	service := e.Service
	for _, c := range changes {
		if c.Service != "" {
			service = "" // the files say whose tags they are, or that isn't known
		}
	}
	var out []*bumped
	at := map[place]int{}
	for _, c := range changes {
		p := place{service, e.Env}
		if c.Service != "" {
			p.service = c.Service
		}
		if c.Env != nil {
			p.env = *c.Env
		}
		i, ok := at[p]
		if !ok {
			i = len(out)
			at[p] = i
			out = append(out, &bumped{event: e, place: p, sure: c.Env != nil, read: true})
		}
		out[i].tags = append(out[i].tags, c)
	}
	return out
}

// byPlace is bumpedPlaces as events, each with its own place and only the tags for it.
// An event that sets no tags stays as it is.
func byPlace(e model.Event) []model.Event {
	if !hasPlaces(&e) {
		return []model.Event{e}
	}
	parts := bumpedPlaces(&e)
	if len(parts) == 1 && parts[0].place == (place{e.Service, e.Env}) {
		return []model.Event{e}
	}
	out := make([]model.Event, 0, len(parts))
	for _, p := range parts {
		ev := e
		if p.place.service != e.Service {
			ev.Service, ev.Owner = p.place.service, ""
		}
		ev.Env = p.place.env
		payload, err := json.Marshal(map[string]any{"image_bumps": p.changes()})
		if err != nil {
			return []model.Event{e} // can't happen for strings
		}
		ev.Payload = string(payload)
		out = append(out, ev)
	}
	return out
}

// promotion is a manifests revision that brings an app commit to a place. The sha is ""
// if the tag names none.
type promotion struct {
	ref string
	place
	sha string
}

// promotionsOf lists the app commits that a merge or push brings.
func promotionsOf(e model.Event, tags *normalize.TagResolver) []promotion {
	var out []promotion
	for _, part := range byPlace(e) {
		if len(bumpedTags(part.Payload)) > 0 {
			out = append(out, promotion{e.Ref, place{part.Service, part.Env}, firstBumpSha(part.Payload, tags)})
		}
	}
	return out
}

// promotedSha is the app commit that promotions brought to a deploy, "" when it can't be
// told. The service's own come first; others count too, since a deploy's service often
// has another name than the repo.
func promotedSha(promotions []promotion, d model.Event) string {
	sha, own := "", false
	for _, p := range promotions {
		if !refsMatch(p.ref, d.Ref) || !sameEnv(p.env, d.Env) {
			continue
		}
		switch mine := p.service == d.Service; {
		case mine && !own:
			sha, own = p.sha, true
		case own && !mine, !mine && p.sha == "":
		case sha == "":
			sha = p.sha
		case !refsMatch(sha, p.sha):
			return ""
		}
	}
	return sha
}
