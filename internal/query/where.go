// Package query implements the composed queries — where, diff, handoff —
// on top of the store's read pool. SPEC §6.
package query

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

var hexRef = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// WhereEnv is one environment's view of a change's journey.
type WhereEnv struct {
	Env     string       `json:"env"`
	Intent  *model.Event `json:"intent,omitempty"`  // merge/push that targeted this env
	Applied *model.Event `json:"applied,omitempty"` // latest deploy carrying the change
	LagMS   *int64       `json:"lag_ms,omitempty"`  // applied.ts - intent.ts
	Removed *model.Event `json:"removed,omitempty"` // what ended all of its deploys
	// The deploy or rollback of an earlier version that runs there now.
	RolledBack *model.Event `json:"rolled_back,omitempty"`
	Unknown    []string     `json:"unknown,omitempty"` // explicit gaps, never guessed
}

// WhereReport is the full BUILD → INTENT → APPLIED picture for one ref.
type WhereReport struct {
	Input   string        `json:"input"`
	Sha     string        `json:"sha"` // longest known form
	Builds  []model.Event `json:"builds"`
	Intents []model.Event `json:"intents"`
	Envs    []WhereEnv    `json:"envs"`
	// Environments that have applied the commit, where it changed nothing.
	Unchanged []string `json:"unchanged,omitempty"`
	// Objects that an earlier commit broke, and that this one doesn't repair.
	StillFailing []StillFailing `json:"still_failing,omitempty"`
	Notes        []string       `json:"notes,omitempty"`
}

// Where composes a change's journey. input is a git sha (short or full) or
// an image tag resolvable through tag_patterns.
func Where(ctx context.Context, st *store.Store, tags *normalize.TagResolver, input string, previews model.Previews) (*WhereReport, error) {
	// Envs starts non-nil: it is built by conditional appends, and the JSON
	// contract says array, never null (a sha legitimately reaches no env —
	// e.g. superseded before any reconcile — and clients index the list).
	r := &WhereReport{Input: input, Envs: []WhereEnv{}}

	sha := strings.ToLower(strings.TrimSpace(input))
	if !hexRef.MatchString(sha) {
		resolved := tags.Resolve(input)
		if resolved == "" {
			// Not a git sha, and no commit in it — e.g. an OCI content
			// digest (`name@sha256:…`) or a Helm chart version, both of which
			// carry no git lineage, or simply a typo. This is a legitimate
			// "nothing to trace" answer, not a client error: return an empty
			// journey with a note so the UI/CLI explain rather than 400.
			r.Notes = append(r.Notes, fmt.Sprintf(
				"%q is no git commit and holds none, so there is nothing to trace. If your image tags hold one, add a tag_pattern", input))
			return r, nil
		}
		r.Notes = append(r.Notes, fmt.Sprintf("tag %q resolved to sha %s", input, resolved))
		sha = resolved
	}
	r.Sha = sha

	// BUILD — kind=build with a ref prefix match.
	builds, err := st.EventsByRefPrefix(ctx, sha, []model.Kind{model.KindBuild})
	if err != nil {
		return nil, err
	}
	r.Builds = builds
	for _, b := range builds {
		if len(b.Ref) > len(r.Sha) && strings.HasPrefix(b.Ref, sha) {
			r.Sha = b.Ref // expand to the full sha when a build knows it
		}
	}

	// INTENT — the commit itself merged/pushed, plus merges whose enriched
	// payload bumps a tag that resolves back to this sha.
	direct, err := st.EventsByRefPrefix(ctx, sha, []model.Kind{model.KindMerge, model.KindPush})
	if err != nil {
		return nil, err
	}
	needle := sha
	if len(needle) > 7 {
		needle = needle[:7] // sha-embedded tags always contain the short form
	}
	candidates, err := st.EventsPayloadContaining(ctx, needle, []model.Kind{model.KindMerge, model.KindPush})
	if err != nil {
		return nil, err
	}
	intents := map[string]model.Event{}
	for _, ev := range direct {
		intents[ev.ID] = ev
	}
	for _, ev := range candidates {
		if bumpsResolveTo(ev.Payload, tags, r.Sha) {
			intents[ev.ID] = ev
		}
	}
	r.Intents = sortByTS(intents)

	// APPLIED — deploys whose ref equals a candidate manifest revision, or
	// whose artifact carries a tag resolving to the sha.
	revisions := map[string]bool{r.Sha: true}
	for _, in := range r.Intents {
		if in.Ref != "" {
			revisions[in.Ref] = true
		}
	}
	deploysByID := map[string]model.Event{}
	for rev := range revisions {
		ds, err := st.EventsByRefPrefix(ctx, rev, model.DeployKinds)
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			deploysByID[d.ID] = d
		}
	}
	artifactHits, err := st.EventsArtifactContaining(ctx, needle, model.DeployKinds)
	if err != nil {
		return nil, err
	}
	for _, d := range artifactHits {
		if chart, _ := d.ChartFromGit(); refsMatch(chart, r.Sha) || slices.ContainsFunc(append(d.Artifacts(), d.Artifact), func(image string) bool {
			return resolvesTo(tags, image, r.Sha)
		}) {
			deploysByID[d.ID] = d
		}
	}

	if err := addSkipped(ctx, st, tags, r, deploysByID); err != nil {
		return nil, err
	}
	unsure, err := onlyRunning(ctx, st, tags, r, deploysByID)
	if err != nil {
		return nil, err
	}

	// Group per env: latest deploy wins; pair with the merge that bumped this
	// env to the version before the deploy, else the intent whose ref matches
	// the deploy's revision (fallback: latest intent).
	byEnv := map[string][]model.Event{}
	for _, d := range deploysByID {
		byEnv[d.Env] = append(byEnv[d.Env], d)
	}
	for env, ds := range byEnv {
		sort.Slice(ds, func(i, j int) bool { return ds[i].TS.Before(ds[j].TS) })
		applied := ds[len(ds)-1]
		we := WhereEnv{Env: env, Applied: &applied}
		if env == "" {
			we.Unknown = append(we.Unknown, "deploy has no env — check rules / wtc doctor")
		} else if we.Removed, err = goneSince(ctx, st, env, ds); err != nil {
			return nil, err
		}
		if env != "" && we.Removed == nil {
			if we.RolledBack, err = wentBack(ctx, st, env, ds); err != nil {
				return nil, err
			}
		}

		if why := unsure[applied.ID]; why != "" {
			we.Unknown = append(we.Unknown, why)
		}

		var intent, promotion *model.Event
		for i := range r.Intents { // later intents win (list is ts-ascending)
			in := &r.Intents[i]
			if chart, _ := applied.ChartFromGit(); refsMatch(in.Ref, applied.Ref) || refsMatch(in.Ref, chart) {
				intent = in
			}
			if env != "" && !in.TS.After(applied.TS) && slices.ContainsFunc(byPlace(*in), func(part model.Event) bool {
				return part.Env == env && promotes(part, tags, r.Sha)
			}) {
				promotion = in
			}
		}
		if promotion != nil {
			intent = promotion
		}
		preview := previews.Match(env) // deployed before anything is merged
		if intent == nil && len(r.Intents) > 0 && !preview {
			intent = &r.Intents[len(r.Intents)-1]
			we.Unknown = append(we.Unknown, "intent matched by recency, not revision")
		}
		if intent != nil {
			we.Intent = intent
			lag := applied.TS.Sub(intent.TS).Milliseconds()
			we.LagMS = &lag
		} else if !preview {
			we.Unknown = append(we.Unknown, "no intent event found (merge/push not ingested or not enriched)")
		}
		r.Envs = append(r.Envs, we)
	}
	sort.Slice(r.Envs, func(i, j int) bool { return r.Envs[i].Env < r.Envs[j].Env })

	services := set{}
	for _, d := range deploysByID {
		services.add(d.Service)
	}
	notes, err := changedNothing(ctx, st, r, services)
	if err != nil {
		return nil, err
	}
	known := len(r.Builds)+len(r.Intents)+len(r.Envs) > 0
	if known && len(r.Builds) == 0 {
		r.Notes = append(r.Notes, "no build events for this sha (unknown, not fatal)")
	}
	switch {
	case len(r.Envs)+len(notes) > 0:
	case known:
		notes = []string{"not applied to any environment yet"}
	default:
		notes = []string{"nothing is recorded about " + r.Sha}
	}
	r.Notes = append(r.Notes, notes...)
	return r, nil
}

// removalsMax bounds how many removals after a deploy are looked at.
const removalsMax = 500

// goneSince finds the removal that ended the last of an env's deploys, nil if one of them
// is still there. A service can consist of several objects and run in several clusters.
func goneSince(ctx context.Context, st *store.Store, env string, deploys []model.Event) (*model.Event, error) {
	services := set{}
	for _, d := range deploys {
		if d.Service == "" {
			return nil, nil
		}
		services.add(d.Service)
	}
	removals, _, err := st.ListEvents(ctx, store.Filter{
		Envs: []string{env}, Services: services.sorted(), Kinds: []string{string(model.KindRemoval)},
		Since: deploys[0].TS, Limit: removalsMax,
	})
	if err != nil {
		return nil, err
	}
	slices.Reverse(removals) // oldest first
	var last *model.Event
	for _, d := range deploys {
		i := slices.IndexFunc(removals, func(r model.Event) bool {
			return r.Status == model.StatusSucceeded && store.Removed(r, d)
		})
		if i < 0 {
			return nil, nil
		}
		if last == nil || removals[i].TS.After(last.TS) {
			last = &removals[i]
		}
	}
	return last, nil
}

// wentBack finds the deploy or rollback of an earlier version that took the place of an
// env's deploys and runs there now, nil if one of them wasn't replaced like that. They are
// sorted, oldest first.
func wentBack(ctx context.Context, st *store.Store, env string, deploys []model.Event) (*model.Event, error) {
	first, last := map[target]model.Event{}, map[target]model.Event{}
	for _, d := range deploys {
		if d.Service == "" {
			return nil, nil
		}
		at := target{env, d.Cluster, d.Service}
		if _, ok := first[at]; !ok {
			first[at] = d
		}
		last[at] = d
	}
	var latest *model.Event
	for at := range last {
		f := store.Filter{
			Envs: []string{env}, Services: []string{at.service}, Kinds: deployKinds,
			Statuses: []string{string(model.StatusSucceeded)}, Limit: skippedMax,
		}
		if at.cluster != "" {
			f.Clusters = []string{at.cluster}
		}
		worked, _, err := st.ListEvents(ctx, f)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(worked, func(e model.Event) bool { return store.Follows(e, last[at]) })
		if i < 0 || worked[i].ID == last[at].ID {
			return nil, nil
		}
		now := worked[i]
		img, err := imagesFor(ctx, st, worked, time.Time{})
		if err != nil {
			return nil, err
		}
		before, since := false, false
		for _, e := range worked[i+1:] {
			if img.again(now, e) {
				earlier := store.Follows(first[at], e)
				before, since = before || earlier, since || !earlier
			}
		}
		// The deploy that a rollback goes back to can be too long ago to know.
		if !before && (since || now.Kind != model.KindRollback) {
			return nil, nil
		}
		if latest == nil || now.TS.After(latest.TS) {
			latest = &now
		}
	}
	return latest, nil
}

// changedNothing says which of the other environments the commit was applied to, and
// what came of it. Services are those that it was deployed to somewhere.
func changedNothing(ctx context.Context, st *store.Store, r *WhereReport, services set) ([]string, error) {
	reconciles, err := st.EventsByRefPrefix(ctx, r.Sha, []model.Kind{model.KindReconcile})
	if err != nil {
		return nil, err
	}
	found := sumUp(slices.DeleteFunc(reconciles, func(e model.Event) bool {
		return e.Env == "" || slices.ContainsFunc(r.Envs, func(we WhereEnv) bool { return we.Env == e.Env })
	}), services)
	var notes []string
	if len(found.unchanged) > 0 {
		r.Unchanged = found.unchanged.sorted()
		notes = append(notes, model.Names(r.Unchanged)+" applied this commit, which changed nothing there")
	}
	for _, env := range slices.Sorted(maps.Keys(found.handed)) {
		notes = append(notes, fmt.Sprintf("%s handed this commit to %s, which reported no change", env, model.Names(found.handed[env].sorted())))
	}
	for _, env := range slices.Sorted(maps.Keys(found.failing)) {
		for _, o := range found.failing[env].sorted() {
			r.StillFailing = append(r.StillFailing, StillFailing{Env: env, Object: o})
			notes = append(notes, fmt.Sprintf("%s still fails in %s with this commit, for the same reason as before", o, env))
		}
	}
	return notes, nil
}

// placedIntents are the intents, once for every place they set tags in.
func (r *WhereReport) placedIntents() []model.Event {
	var out []model.Event
	for _, in := range r.Intents {
		out = append(out, byPlace(in)...)
	}
	return out
}

// brings reports whether the commit of a deploy holds a promotion of the sha for it.
// Tags of its own service decide, if there are any.
func brings(placed []model.Event, d model.Event, tags *normalize.TagResolver, sha string) bool {
	some, own, ownBrings := false, false, false
	for _, in := range placed {
		if !refsMatch(in.Ref, d.Ref) || !sameEnv(in.Env, d.Env) {
			continue
		}
		found := promotes(in, tags, sha)
		some = some || found
		if in.Service == d.Service {
			own, ownBrings = true, ownBrings || found
		}
	}
	if own {
		return ownBrings
	}
	return some
}

// promotes reports whether an intent brings the sha to its env, or is itself the
// commit asked for and brings something else there.
func promotes(in model.Event, tags *normalize.TagResolver, sha string) bool {
	return bumpsResolveTo(in.Payload, tags, sha) || refsMatch(in.Ref, sha) && len(bumpedTags(in.Payload)) > 0
}

// skippedMax bounds how many deploys after a promotion are looked at.
const skippedMax = 200

// addSkipped finds the deploys of promotions that were never applied by themselves
// because the next commit came first. That one holds the promotion as well.
func addSkipped(ctx context.Context, st *store.Store, tags *normalize.TagResolver, r *WhereReport, deploys map[string]model.Event) error {
	for _, in := range r.placedIntents() {
		if in.Env == "" || in.Service == "" || !promotes(in, tags, r.Sha) {
			continue
		}
		applied := false
		for _, d := range deploys {
			applied = applied || d.Env == in.Env && (!manifestsOnly(d) || refsMatch(d.Ref, in.Ref))
		}
		if applied {
			continue
		}
		later, _, err := st.ListEvents(ctx, store.Filter{
			Envs: []string{in.Env}, Services: []string{in.Service}, Kinds: deployKinds,
			Since: in.TS, Limit: skippedMax,
		})
		if err != nil {
			return err
		}
		img, err := imagesFor(ctx, st, later, time.Time{})
		if err != nil {
			return err
		}
		var first *model.Event
		for i := range slices.Backward(later) { // oldest first
			d := &later[i]
			if refsMatch(img.of(*d).by, in.Ref) && (first == nil || first.Status != model.StatusSucceeded && d.Status == model.StatusSucceeded) {
				first = d
			}
		}
		if first != nil {
			deploys[first.ID] = *first
		} else if slices.ContainsFunc(later, commitUnknown) {
			r.Notes = append(r.Notes, fmt.Sprintf("Helm upgraded %s in %s after the change was merged, but that deploy's commit isn't known", in.Service, in.Env))
		}
	}
	return nil
}

// onlyRunning takes out the deploys that have the commit's manifests but run another
// image: a service repo that holds the overlays of all environments is applied to
// all of them with every commit. It returns the ids of those that it can't tell
// about, and why.
func onlyRunning(ctx context.Context, st *store.Store, tags *normalize.TagResolver, r *WhereReport, deploys map[string]model.Event) (map[string]string, error) {
	img, err := imagesFor(ctx, st, slices.Collect(maps.Values(deploys)), time.Time{})
	if err != nil {
		return nil, err
	}
	asked := slices.ContainsFunc(r.Intents, func(in model.Event) bool {
		return refsMatch(in.Ref, r.Sha) && len(bumpedTags(in.Payload)) > 0
	})

	placed := r.placedIntents()
	unsure := map[string]string{}
	other, has := map[string]model.Event{}, map[string]string{} // latest per env, and what it has of the commit
	runs := set{}
	for id, d := range deploys {
		direct, part := refsMatch(d.Ref, r.Sha), "manifests"
		if chart, manifests := d.ChartFromGit(); refsMatch(chart, r.Sha) && !refsMatch(manifests, r.Sha) {
			direct, part = true, "chart"
		}
		if !manifestsOnly(d) || asked && (direct || refsMatch(img.of(d).by, r.Sha)) { // the question is about the manifests
			runs.add(d.Env)
			continue
		}
		tag := img.tag(d)
		sha := tags.Resolve(tag)
		switch {
		case refsMatch(sha, r.Sha):
		case sha != "":
			delete(deploys, id)
			if o, ok := other[d.Env]; direct && (!ok || d.TS.After(o.TS)) {
				other[d.Env], has[d.Env] = d, part
			}
			continue
		case direct && tag != "":
			unsure[id] = fmt.Sprintf("it has this commit's %s, and runs the image %s, which names no commit", part, tag)
		case direct:
			unsure[id] = fmt.Sprintf("it has this commit's %s; which image it runs is unknown", part)
		case !brings(placed, d, tags, r.Sha):
			delete(deploys, id) // the promotion was for another environment or service
			continue
		}
		runs.add(d.Env)
	}
	for _, env := range slices.Sorted(maps.Keys(other)) {
		if !runs[env] && env != "" {
			r.Notes = append(r.Notes, fmt.Sprintf("%s has the %s of this commit, but runs the image %s", env, has[env], img.tag(other[env])))
		}
	}
	return unsure, nil
}

// SortEnvs puts the envs in promotion order; empty = well-known names.
func (r *WhereReport) SortEnvs(order []string) {
	compare := byStage(order)
	slices.SortStableFunc(r.Envs, func(a, b WhereEnv) int { return compare(a.Env, b.Env) })
	slices.SortStableFunc(r.Unchanged, compare)
}

// bumpsResolveTo reports whether payload's image_bumps contain a new tag
// resolving to sha (prefix match — tags may embed the short form).
func bumpsResolveTo(payload string, tags *normalize.TagResolver, sha string) bool {
	return slices.ContainsFunc(bumpedTags(payload), func(tag string) bool { return resolvesTo(tags, tag, sha) })
}

func resolvesTo(tags *normalize.TagResolver, tag, sha string) bool {
	got := tags.Resolve(tag)
	if got == "" {
		return false
	}
	return refsMatch(got, sha)
}

// refsMatch reports whether two non-empty shas denote the same commit —
// equal, or one is a prefix of the other (short vs full form).
func refsMatch(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func sortByTS(m map[string]model.Event) []model.Event {
	out := make([]model.Event, 0, len(m))
	for _, ev := range m {
		out = append(out, ev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS.Before(out[j].TS) })
	return out
}
