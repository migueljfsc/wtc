// Package query implements the composed queries — where, diff, handoff —
// on top of the store's read pool. SPEC §6.
package query

import (
	"cmp"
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
	Applied *model.Event `json:"applied,omitempty"` // when the change arrived, or the last attempt at that
	LagMS   *int64       `json:"lag_ms,omitempty"`  // applied.ts - intent.ts
	Again   *model.Event `json:"again,omitempty"`   // what brought it back the last time, after another version ran
	Removed *model.Event `json:"removed,omitempty"` // what ended all of its deploys
	// What runs there now instead: the deploy or rollback that went back to an earlier
	// version, or else the first deploy of a later one.
	RolledBack *model.Event `json:"rolled_back,omitempty"`
	Replaced   *model.Event `json:"replaced,omitempty"`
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
	// Environments that all of its files belong to. Empty if others can be meant as well.
	OnlyFor []string `json:"only_for,omitempty"`
	// Objects that an earlier commit broke, and that this one doesn't repair.
	StillFailing []StillFailing `json:"still_failing,omitempty"`
	Notes        []string       `json:"notes,omitempty"`

	noted set // the environments that a note says about what they run instead
}

// Where composes a change's journey. input is a git sha (short or full), an image tag that
// leads to one, or a version that a git tag gave to one.
func Where(ctx context.Context, st *store.Store, tags *normalize.TagResolver, input string, previews model.Previews) (*WhereReport, error) {
	// Envs starts non-nil: it is built by conditional appends, and the JSON
	// contract says array, never null (a sha legitimately reaches no env —
	// e.g. superseded before any reconcile — and clients index the list).
	r := &WhereReport{Input: input, Envs: []WhereEnv{}, noted: set{}}

	sha := strings.ToLower(strings.TrimSpace(input))
	if !hexRef.MatchString(sha) {
		resolved := tags.Commit(strings.TrimSpace(input), "")
		if named := tags.Named(strings.TrimSpace(input)); resolved == "" && len(named) > 0 {
			var where []string
			for _, at := range slices.Sorted(maps.Keys(named)) {
				resolved = named[at]
				where = append(where, short(named[at])+" of "+at)
			}
			if len(named) > 1 {
				first := slices.Min(slices.Collect(maps.Keys(named)))
				r.Notes = append(r.Notes, fmt.Sprintf("%q can be %s. Name the image as well, as in %s:%s",
					input, model.Names(where), first[strings.LastIndexAny(first, "/ ")+1:], input))
				return r, nil
			}
		}
		if resolved == "" {
			// Not a git sha, and no commit in it — e.g. an OCI content
			// digest (`name@sha256:…`) or a Helm chart version, both of which
			// carry no git lineage, or simply a typo. This is a legitimate
			// "nothing to trace" answer, not a client error: return an empty
			// journey with a note so the UI/CLI explain rather than 400.
			r.Notes = append(r.Notes, fmt.Sprintf(
				"%q is no git commit and no version of one, so there is nothing to trace. If your image tags hold a commit, add a tag_pattern", input))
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
	artifactHits, err := st.EventsArtifactContaining(ctx, needle, model.DeployKinds)
	if err != nil {
		return nil, err
	}
	for _, version := range tags.Versions(sha) { // these hold no sha
		if !strings.Contains(version, ".") {
			continue // "1" is in nearly every event
		}
		more, err := st.EventsPayloadContaining(ctx, version, []model.Kind{model.KindMerge, model.KindPush})
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, more...)
		if more, err = st.EventsArtifactContaining(ctx, version, model.DeployKinds); err != nil {
			return nil, err
		}
		artifactHits = append(artifactHits, more...)
	}
	intents := map[string]model.Event{}
	for _, ev := range direct {
		intents[ev.ID] = ev
	}
	for _, ev := range candidates {
		if slices.ContainsFunc(byPlace(ev), func(part model.Event) bool { return bumpsResolveTo(part, tags, r.Sha) }) {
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
	for _, d := range artifactHits {
		if chart, _ := d.ChartFromGit(); refsMatch(chart, r.Sha) || namesCommit(d, tags, r.Sha) {
			deploysByID[d.ID] = d
		}
	}

	if err := addSkipped(ctx, st, tags, r, deploysByID); err != nil {
		return nil, err
	}
	j, err := journeyOf(ctx, st, tags, r.Sha, direct)
	if err != nil {
		return nil, err
	}
	with := j.deploysWith(r.Sha)
	unsure, err := onlyRunning(ctx, st, tags, r, deploysByID, with)
	if err != nil {
		return nil, err
	}
	if err := addReplaced(ctx, st, tags, r, candidates, deploysByID); err != nil {
		return nil, err
	}
	brought := map[string]bool{} // by a version that was built later
	for _, d := range with {
		if _, ok := deploysByID[d.ID]; !ok {
			deploysByID[d.ID], brought[d.ID] = d, true
		}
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
		applied := arrival(ds)
		we := WhereEnv{Env: env, Applied: &applied}
		if env == "" {
			we.Unknown = append(we.Unknown, "deploy has no env — check rules / wtc doctor")
		} else if we.Removed, err = goneSince(ctx, st, env, ds); err != nil {
			return nil, err
		}
		if env != "" && we.Removed == nil {
			if err = we.after(ctx, st, ds, j, r.Sha); err != nil {
				return nil, err
			}
		}

		if why := unsure[applied.ID]; why != "" {
			we.Unknown = append(we.Unknown, why)
		}

		var intent, promotion, own *model.Event
		for i := range r.Intents { // later intents win (list is ts-ascending)
			in := &r.Intents[i]
			if refsMatch(in.Ref, r.Sha) {
				own = in
			}
			if chart, _ := applied.ChartFromGit(); refsMatch(in.Ref, applied.Ref) || refsMatch(in.Ref, chart) {
				intent = in
			}
			if env != "" && !in.TS.After(applied.TS) && slices.ContainsFunc(byPlace(*in), func(part model.Event) bool {
				return part.Env == env && promotes(part, tags, r.Sha)
			}) {
				promotion = in
			}
		}
		if promotion == nil && brought[applied.ID] {
			promotion = cmp.Or(j.promotionOf(applied), intent, own)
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
	if err := r.nameDeploys(ctx, st, tags); err != nil {
		return nil, err
	}

	services := set{}
	for _, d := range deploysByID {
		services.add(d.Service)
	}
	notes, err := changedNothing(ctx, st, r, services, j == nil || j.arrivesApplied(short(r.Sha)))
	if err != nil {
		return nil, err
	}
	without, err := j.without(ctx, st, r, previews)
	if err != nil {
		return nil, err
	}
	notes = append(notes, without...)
	known := len(r.Builds)+len(r.Intents)+len(r.Envs) > 0
	if known && len(r.Builds) == 0 {
		r.Notes = append(r.Notes, "no build events for this sha (unknown, not fatal)")
	}
	if j != nil {
		if r.OnlyFor = j.from.line.commits[short(r.Sha)].envs().sorted(); len(r.OnlyFor) > 0 {
			r.Notes = append(r.Notes, "all of its files are for "+model.Names(r.OnlyFor))
		}
	}
	switch {
	case len(r.Envs)+len(notes) > 0:
	case known:
		notes = []string{"no deploy of it is known"}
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

// perTarget splits up an env's deploys by where they went, each oldest first as before.
func perTarget(deploys []model.Event) map[target][]model.Event {
	out := map[target][]model.Event{}
	for _, d := range deploys {
		at := target{d.Env, d.Cluster, d.Service}
		out[at] = append(out[at], d)
	}
	return out
}

func worked(e model.Event) bool { return e.Status == model.StatusSucceeded }

// arrival is the deploy with which a version had arrived everywhere in an env: the last
// among the first that worked for each service and cluster. Where none did, it is the last
// attempt that counts.
func arrival(deploys []model.Event) model.Event {
	var latest model.Event
	for _, ds := range perTarget(deploys) {
		d := ds[len(ds)-1]
		if i := slices.IndexFunc(ds, worked); i >= 0 {
			d = ds[i]
		}
		if d.TS.After(latest.TS) {
			latest = d
		}
	}
	return latest
}

// after fills in what came after the deploys of a version, which are sorted, oldest first.
// Another version only counts if it took this one's place for every service, cluster and
// object.
// j tells which of them have the change sha as well, nil if that isn't known.
func (we *WhereEnv) after(ctx context.Context, st *store.Store, deploys []model.Event, j *journey, sha string) error {
	latest := func(a, b *model.Event) *model.Event {
		if a == nil || b != nil && b.TS.After(a.TS) {
			return b
		}
		return a
	}
	perSpot := map[spot][]model.Event{}
	for _, d := range deploys {
		perSpot[spotOf(d)] = append(perSpot[spotOf(d)], d)
	}
	var now *model.Event
	stays, back := false, true
	for at, ds := range perSpot {
		if at.service == "" {
			stays = true
			continue
		}
		last := ds[len(ds)-1]
		f := store.Filter{
			Envs: []string{at.env}, Services: []string{at.service}, Kinds: deployKinds,
			Statuses: []string{string(model.StatusSucceeded)}, Limit: skippedMax,
		}
		f.Clusters = maybeOn(at.cluster)
		all, _, err := st.ListEvents(ctx, f)
		if err != nil {
			return err
		}
		slices.Reverse(all) // oldest first
		img, err := imagesNear(ctx, st, append(slices.Clone(all), last))
		if err != nil {
			return err
		}
		has := func(e model.Event) bool {
			if there, known := j.inDeploy(e, sha); known {
				return there
			}
			return img.again(e, last) || slices.ContainsFunc(ds, func(d model.Event) bool { return d.ID == e.ID })
		}
		for _, on := range at.within(all) {
			there := slices.DeleteFunc(slices.Clone(all), func(e model.Event) bool {
				in := spotOf(e)
				return in != on && !in.covers(on) || !store.Follows(e, last) && !store.Follows(last, e)
			})
			again, other, wentBack := instead(there, ds, img, has)
			we.Again = latest(we.Again, again)
			if other == nil {
				stays = true
				continue
			}
			now = latest(now, other)
			if _, known := j.inDeploy(*other, sha); !known { // otherwise it is one from before the change
				back = back && wentBack
			}
		}
	}
	switch {
	case stays:
	case back:
		we.RolledBack = now
	default:
		we.Replaced = now
	}
	return nil
}

// within lists the spots that something without a cluster or an object can have happened to,
// among those of the deploys given. Mostly that is the spot itself.
func (s spot) within(deploys []model.Event) []spot {
	in := map[spot]bool{}
	for _, d := range deploys {
		if o := spotOf(d); s.covers(o) {
			in[o] = true
		}
	}
	for v := range in {
		for o := range in {
			if v.covers(o) {
				delete(in, v)
			}
		}
	}
	if len(in) == 0 {
		return []spot{s}
	}
	return slices.Collect(maps.Keys(in))
}

// instead finds what runs in a spot now instead of a version, nil if that is still there:
// the first deploy of it, and whether it went back to what ran before. again is the deploy
// that brought the version back the last time. all has the deploys that worked, oldest first,
// and ds those of the version.
func instead(all, ds []model.Event, img *images, has func(model.Event) bool) (again, now *model.Event, back bool) {
	first, last := ds[0], ds[len(ds)-1]
	start := func(i int, same func(model.Event) bool) int {
		for i > 0 && same(all[i-1]) {
			i--
		}
		return i
	}
	end := len(all) - 1
	for end >= 0 && !has(all[end]) {
		end--
	}
	if end >= 0 {
		if came := start(end, has); slices.ContainsFunc(all[:came], has) {
			again = &all[came]
		}
	} else { // it never worked, and this did before
		for end = len(all) - 1; end >= 0 && !store.Follows(last, all[end]); {
			end--
		}
	}
	later := all[end+1:]
	if len(later) == 0 {
		return again, nil, false
	}

	// Of several in the same second, any can have been the last. One that ran before says most.
	newest := &later[len(later)-1]
	for i := range later {
		if later[i].TS.Equal(newest.TS) && slices.ContainsFunc(all[:end+1], func(e model.Event) bool {
			return store.Follows(first, e) && img.again(later[i], e)
		}) {
			later[i], *newest = *newest, later[i]
			break
		}
	}
	since := len(later) - 1
	for since > 0 && img.again(later[since-1], *newest) {
		since--
	}
	before, after := false, false
	for _, e := range all[:end+1+since] {
		if img.again(*newest, e) {
			earlier := store.Follows(first, e)
			before, after = before || earlier, after || !earlier
		}
	}
	// The deploy that a rollback goes back to can be too long ago to know.
	return again, &later[since], before || !after && newest.Kind == model.KindRollback
}

// nameDeploys says which versions the deploys brought.
func (r *WhereReport) nameDeploys(ctx context.Context, st *store.Store, tags *normalize.TagResolver) error {
	var found []*model.Event
	for i := range r.Envs {
		we := &r.Envs[i]
		found = append(found, we.Applied, we.Again, we.RolledBack, we.Replaced)
	}
	return nameEach(ctx, st, tags, found...)
}

// changedNothing says which of the other environments the commit was applied to, and
// what came of it. Services are those that it was deployed to somewhere.
// A commit that isn't there until its image is has changed nothing for another reason.
func changedNothing(ctx context.Context, st *store.Store, r *WhereReport, services set, arrivesApplied bool) ([]string, error) {
	reconciles, err := st.EventsByRefPrefix(ctx, r.Sha, []model.Kind{model.KindReconcile})
	if err != nil {
		return nil, err
	}
	found := sumUp(slices.DeleteFunc(reconciles, func(e model.Event) bool {
		return e.Env == "" || slices.ContainsFunc(r.Envs, func(we WhereEnv) bool { return we.Env == e.Env })
	}), services)
	var notes []string
	if len(found.unchanged) > 0 && arrivesApplied {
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
	return bumpsResolveTo(in, tags, sha) || refsMatch(in.Ref, sha) && len(bumpedTags(in.Payload)) > 0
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

// addReplaced finds the deploys of a version that ran before wtc heard of its promotion.
// The next merge to its environment says what it replaced there.
func addReplaced(ctx context.Context, st *store.Store, tags *normalize.TagResolver, r *WhereReport, merges []model.Event, deploys map[string]model.Event) error {
	for i := range merges {
		for _, b := range bumpedPlaces(&merges[i]) {
			if b.place.env == "" || b.place.service == "" || !slices.ContainsFunc(b.changes(), func(c model.ImageBump) bool { return resolvesTo(tags, c.Old, b.place.service, r.Sha) }) {
				continue
			}
			known := false
			for _, d := range deploys {
				known = known || b.place == place{d.Service, d.Env}
			}
			if known {
				continue
			}
			before, _, err := st.ListEvents(ctx, store.Filter{
				Envs: []string{b.place.env}, Services: []string{b.place.service}, Kinds: deployKinds,
				Until: merges[i].TS, Limit: skippedMax,
			})
			if err != nil {
				return err
			}
			img, err := imagesFor(ctx, st, before, time.Time{})
			if err != nil {
				return err
			}
			for _, d := range before {
				if resolvesTo(tags, img.tag(d), d.Service, r.Sha) {
					deploys[d.ID] = d
				}
			}
		}
	}
	return nil
}

// onlyRunning takes out the deploys that have the commit's manifests but run another
// image: a service repo that holds the overlays of all environments is applied to
// all of them with every commit. It returns the ids of those that it can't tell
// about, and why. with are deploys that are known to have it.
func onlyRunning(ctx context.Context, st *store.Store, tags *normalize.TagResolver, r *WhereReport, deploys map[string]model.Event, with []model.Event) (map[string]string, error) {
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
	for _, d := range with {
		runs.add(d.Env)
	}
	for id, d := range deploys {
		direct, part := refsMatch(d.Ref, r.Sha), "manifests"
		if chart, manifests := d.ChartFromGit(); refsMatch(chart, r.Sha) && !refsMatch(manifests, r.Sha) {
			direct, part = true, "chart"
		}
		if asked && (direct || refsMatch(img.of(d).by, r.Sha)) { // the question is about the manifests
			runs.add(d.Env)
			continue
		}
		tag := img.tag(d)
		if !manifestsOnly(d) {
			if tag == "" && chart(d) == "" {
				tag = d.Artifact
			}
			if direct || tag == "" || namesCommit(d, tags, r.Sha) {
				runs.add(d.Env)
				continue
			}
		}
		sha := tags.Commit(tag, d.Service)
		switch {
		case refsMatch(sha, r.Sha):
		case sha == "" && tag != "" && !direct:
			delete(deploys, id) // the promotion was for another service
			continue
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
			r.noted.add(env)
		}
	}
	return unsure, nil
}

// SortEnvs puts the envs in promotion order; empty = well-known names.
func (r *WhereReport) SortEnvs(order []string) {
	compare := byStage(order)
	slices.SortStableFunc(r.Envs, func(a, b WhereEnv) int { return compare(a.Env, b.Env) })
	slices.SortStableFunc(r.Unchanged, compare)
	slices.SortStableFunc(r.OnlyFor, compare)
}

// bumpsResolveTo reports whether a merge or push sets a tag that leads to the sha.
func bumpsResolveTo(e model.Event, tags *normalize.TagResolver, sha string) bool {
	return slices.ContainsFunc(bumpedTags(e.Payload), func(tag string) bool { return resolvesTo(tags, tag, e.Service, sha) })
}

// namesCommit reports whether one of the images of a deploy leads to the sha.
func namesCommit(d model.Event, tags *normalize.TagResolver, sha string) bool {
	return slices.ContainsFunc(append(d.Artifacts(), d.Artifact), func(image string) bool {
		return resolvesTo(tags, image, d.Service, sha)
	})
}

func resolvesTo(tags *normalize.TagResolver, tag, service, sha string) bool {
	return refsMatch(tags.Commit(tag, service), sha)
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
