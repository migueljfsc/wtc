package query

import (
	"cmp"
	"context"
	"iter"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// What a comparison of two deploys goes by.
const (
	BasisImage     = "image"     // image tags or artifacts
	BasisCommit    = "commit"    // the app's commit
	BasisManifests = "manifests" // the manifests' commit; its overlays can differ in the image
	BasisChart     = "chart"     // the chart's version; the values can differ
)

// images works out which image tag a GitOps deploy runs. Flux and Argo CD name only
// the commit of the manifests, and where one commit holds the overlays of all
// environments, each of them can run something else. The tag is the one that the
// latest merge or push up to that commit set for the service in that environment, or
// the one that the next replaced.
type images struct {
	bumps    [][]*bumped              // what each merge and push set, oldest first
	about    map[string][]model.Event // by short sha
	services set                      // names that deploys are known by
	byName   map[string][][]*bumped   // the bumps that matter to a service
	found    map[imageKey]image
	unclear  bool // what came before a deploy didn't tell its tag, so it takes all bumps

	needed map[string]bool // collects the ids of the events that decide, unless nil
}

type imageKey struct{ service, env, manifests, chart string }

type image struct {
	tag   string
	since time.Time // when it was set, zero when that isn't known
	by    string    // the commit that set it, likewise
}

// imagesFor looks up what it takes to tell the images of deploys.
func imagesFor(ctx context.Context, st *store.Store, deploys []model.Event, until time.Time) (*images, error) {
	about, err := aboutDeploys(ctx, st, deploys)
	if err != nil || about == nil {
		return nil, err
	}
	return newImages(ctx, st, about, until)
}

// near is how long before a commit imagesNear looks for what set its tags.
const near = 30 * 24 * time.Hour

// imagesNear is imagesFor where only the images of these deploys matter, and not what else
// was ever set for their services. Reading that takes longer than all the rest, and mostly
// a deploy's own commit sets its tag.
func imagesNear(ctx context.Context, st *store.Store, deploys []model.Event) (*images, error) {
	about, err := aboutDeploys(ctx, st, deploys)
	if err != nil || about == nil {
		return nil, err
	}
	i := imagesOf(about)
	var open []model.Event
	var first, last time.Time
	for _, d := range deploys {
		if !manifestsOnly(d) {
			continue
		}
		if commits := i.commits(d.Ref); keyOf(d).chart == "" { // else there are those of the chart as well
			i.look(slices.DeleteFunc(commits, func(e model.Event) bool {
				return e.Status == model.StatusFailed || e.Source != model.SourceFlux && len(e.ImageBumps()) == 0
			}))
			if i.of(d); !i.unclear {
				continue
			}
			delete(i.found, keyOf(d))
		}
		open = append(open, d)
		for _, ref := range madeOf(d) {
			if at, _ := i.merged(ref); !at.IsZero() {
				if first.IsZero() || at.Before(first) {
					first = at
				}
				if at.After(last) {
					last = at
				}
			}
		}
	}
	if len(open) == 0 {
		return i, nil
	}
	if err := i.load(ctx, st, first.Add(-near), last); err != nil {
		return nil, err
	}
	for _, d := range open {
		if i.of(d); i.unclear {
			return newImages(ctx, st, about, time.Time{})
		}
	}
	return i, nil
}

// aboutDeploys are the deploys and what is known about their commits, nil when they all
// name an image themselves.
func aboutDeploys(ctx context.Context, st *store.Store, deploys []model.Event) ([]model.Event, error) {
	refs := set{}
	charts := false
	for _, d := range deploys {
		if manifestsOnly(d) {
			for _, ref := range madeOf(d) {
				refs.add(short(ref))
			}
		}
		charts = charts || chart(d) != ""
	}
	if len(refs) == 0 && !charts {
		return nil, nil
	}
	about, err := st.EventsByShortRefs(ctx, refs.sorted(), slices.Concat(model.DeployKinds, commitKinds))
	if err != nil {
		return nil, err
	}
	return append(about, deploys...), nil
}

// imagesAmong is imagesFor for the events of a period, most of whose deploys have the
// merge or push of their commit in it.
func imagesAmong(ctx context.Context, st *store.Store, events []model.Event, until time.Time) (*images, error) {
	known, missing := set{}, set{}
	for _, e := range events {
		if e.Kind == model.KindMerge || e.Kind == model.KindPush {
			known.add(short(e.Ref))
		}
	}
	for _, e := range events {
		if !e.Kind.Deploys() || !manifestsOnly(e) {
			continue
		}
		for _, ref := range madeOf(e) {
			if !known[short(ref)] {
				missing.add(short(ref))
			}
		}
	}
	if len(missing) > 0 {
		older, err := st.EventsByShortRefs(ctx, missing.sorted(), []model.Kind{model.KindMerge, model.KindPush})
		if err != nil {
			return nil, err
		}
		events = slices.Concat(events, older)
	}
	return newImages(ctx, st, events, until)
}

// newImages takes the deploys and all that is known about their commits.
func newImages(ctx context.Context, st *store.Store, events []model.Event, until time.Time) (*images, error) {
	i := imagesOf(events)
	if i == nil {
		return nil, nil
	}
	return i, i.load(ctx, st, time.Time{}, until)
}

// load searches the merges and pushes of a period that set tags.
func (i *images) load(ctx context.Context, st *store.Store, since, until time.Time) error {
	bumps, err := st.ImageBumps(ctx, since, until)
	if err != nil {
		return err
	}
	i.look(bumps)
	automations := set{}
	for _, e := range bumps {
		if e.Source == model.SourceFlux && !i.services[e.Service] {
			automations.add(e.Service)
		}
	}
	services, err := st.Deployed(ctx, automations.sorted())
	for _, s := range services {
		i.services.add(s)
	}
	return err
}

// look makes these the merges and pushes to search for tags, oldest first.
func (i *images) look(commits []model.Event) {
	i.bumps, i.byName, i.unclear = nil, map[string][][]*bumped{}, false
	for n := range commits {
		i.bumps = append(i.bumps, bumpedPlaces(&commits[n]))
	}
}

// imagesOf is newImages before anything is known of the tags, nil when no deploy needs that.
func imagesOf(events []model.Event) *images {
	i := &images{about: map[string][]model.Event{}, services: set{}, found: map[imageKey]image{}}
	gitops := false
	for _, e := range events {
		if e.Kind.Deploys() {
			i.services.add(e.Service)
			gitops = gitops || manifestsOnly(e) || chart(e) != ""
		}
		if e.Ref != "" {
			i.about[short(e.Ref)] = append(i.about[short(e.Ref)], e)
		}
	}
	if !gitops {
		return nil
	}
	return i
}

// manifestsOnly reports whether a deploy names the commit of its manifests, but no
// image. It may name a Helm chart, whose values are in the manifests.
func manifestsOnly(d model.Event) bool {
	return !ownCommit(d) && (d.Source == model.SourceFlux || d.Source == model.SourceArgoCD) && (d.Artifact == "" || chart(d) != "") && hexRef.MatchString(d.Ref)
}

// madeOf lists the commits that a deploy without an image is made of: that of its
// manifests, and that of its chart, if it comes from git.
func madeOf(d model.Event) []string {
	chart, manifests := d.ChartFromGit()
	if chart == "" {
		return []string{d.Ref}
	}
	return []string{manifests, chart}
}

// ownCommit reports whether an object says itself which commit of the application it
// runs. Flux has that from an annotation.
func ownCommit(d model.Event) bool {
	return d.Source == model.SourceFlux && d.Ref != "" && strings.Contains(d.Payload, `"commit":"`+d.Ref+`"`)
}

// chart is the version of the chart that a Flux HelmRelease was deployed with, ""
// for other deploys. The commit of a chart from git isn't a part of it: any change to
// its repo makes another, as with manifests.
func chart(d model.Event) string {
	version := chartBuild(d)
	if commit, _ := d.ChartFromGit(); commit != "" {
		version = strings.TrimSuffix(version, "+"+commit)
	}
	return version
}

// chartBuild is chart with the commit.
func chartBuild(d model.Event) string {
	if d.Source != model.SourceFlux || digest.MatchString(d.Artifact) {
		return ""
	}
	_, version, _ := strings.Cut(d.Artifact, "@")
	return version
}

// otherChart reports whether two deploys brought other versions of a chart.
func otherChart(a, b model.Event) bool {
	return chart(a) != "" && chart(b) != "" && chart(a) != chart(b)
}

// otherChartCommit reports whether two deploys brought a chart from different commits.
func otherChartCommit(a, b model.Event) bool {
	x, _ := a.ChartFromGit()
	y, _ := b.ChartFromGit()
	return x != "" && y != "" && x != y
}

// commitUnknown reports whether a deploy names a chart, but not what its values are.
func commitUnknown(d model.Event) bool { return chart(d) != "" && d.Ref == "" }

// tag is the image tag a deploy runs, "" when it can't be told.
func (i *images) tag(d model.Event) string {
	if ownCommit(d) {
		return short(d.Ref) // which tells the image as well as its tag does
	}
	return i.of(d).tag
}

// appSha is the app commit that a deploy names itself, or that is in the name of its
// image or chart.
func (i *images) appSha(tags *normalize.TagResolver, d model.Event) string {
	if ownCommit(d) {
		return d.Ref
	}
	return cmp.Or(tags.Commit(i.tag(d), d.Service), tags.Commit(d.Artifact, d.Service))
}

func (i *images) of(d model.Event) image {
	if i == nil || !manifestsOnly(d) || d.Service == "" || d.Env == "" {
		return image{}
	}
	key := keyOf(d)
	img, ok := i.found[key]
	if !ok {
		img = i.find(d, key.manifests, key.chart)
		i.found[key] = img
	}
	return img
}

func keyOf(d model.Event) imageKey {
	chart, manifests := d.ChartFromGit()
	if chart == "" {
		manifests = d.Ref
	}
	return imageKey{d.Service, d.Env, manifests, chart}
}

// merged is a commit's place in history. A deploy can be much younger, when it goes
// back to an old commit.
func (i *images) merged(ref string) (at time.Time, repo string) {
	for _, e := range i.commits(ref) {
		if e.TS.After(at) {
			at = e.TS
		}
		repo = cmp.Or(repo, e.Repo)
	}
	return at, repo
}

// commits are the merges and pushes of a commit.
func (i *images) commits(ref string) []model.Event {
	var out []model.Event
	for _, e := range i.about[short(ref)] {
		if (e.Kind == model.KindMerge || e.Kind == model.KindPush) && refsMatch(e.Ref, ref) {
			out = append(out, e)
		}
	}
	return out
}

func (i *images) find(d model.Event, manifests, chart string) image {
	at, repo := i.merged(manifests)
	if at.IsZero() {
		return image{} // commits get there that wtc doesn't hear of, perhaps with other tags
	}
	repo = cmp.Or(d.Repo, repo)
	repos := []string{repo}

	bumps := i.relevant(d.Service)
	next := sort.Search(len(bumps), func(n int) bool { return bumps[n][0].event.TS.After(at) })
	// The values of a chart from git can set tags as well, up to its own commit.
	if chartAt, chartRepo := i.merged(chart); !chartAt.IsZero() {
		repos = append(repos, chartRepo)
		if chartRepo == repo && at.After(chartAt) {
			chartAt = at
		}
		var there, later [][]*bumped
		for n, b := range bumps {
			in := n < next
			if b[0].event.Repo == chartRepo {
				in = !b[0].event.TS.After(chartAt)
			}
			if in {
				there = append(there, b)
			} else {
				later = append(later, b)
			}
		}
		bumps, next = slices.Concat(there, later), len(there)
	}
	tag, b := i.nearest(slices.Backward(bumps[:next]), d, repos, introduced, replaced)
	if tag != "" {
		return image{tag, b.TS, b.Ref}
	}
	i.unclear = true
	tag, _ = i.nearest(slices.All(bumps[next:]), d, repos, replaced, introduced)
	return image{tag: tag}
}

func introduced(c model.ImageBump) string { return c.New }
func replaced(c model.ImageBump) string   { return c.Old }

// nearest goes through merges and pushes until one sets a tag for the deploy's service
// and environment. It returns the tag on the near side of it, "" when another one may
// have come between. repos are those of the deploy's manifests and chart, "" when unknown.
func (i *images) nearest(bumps iter.Seq2[int, []*bumped], d model.Event, repos []string, near, far func(model.ImageBump) string) (string, *model.Event) {
	others := map[string]*model.Event{} // what set or replaced a tag of something with another name
	stop := func(tag string, because ...*model.Event) (string, *model.Event) {
		for _, e := range because {
			if i.needed != nil {
				i.needed[e.ID] = true
			}
		}
		return tag, because[0]
	}
	for _, parts := range bumps {
		// What is set for exactly this place counts, whatever else came with it: an
		// overlay beats the base.
		own := slices.IndexFunc(parts, func(b *bumped) bool { return b.place == place{d.Service, d.Env} })
		if own >= 0 {
			e, changes := parts[own].event, parts[own].changes()
			tags := set{}
			for _, c := range changes {
				tags.add(near(c))
			}
			if len(tags) != 1 {
				return stop("", e)
			}
			if other := others[near(changes[0])]; other != nil {
				return stop("", e, other)
			}
			return stop(near(changes[0]), e)
		}
		for _, b := range parts {
			e := b.event
			if b.place.service == d.Service {
				files := set{}
				if !b.sure {
					for _, c := range b.changes() {
						files.add(c.File)
					}
				}
				if b.place.env == "" || len(files) > 1 {
					return stop("", e) // it may have changed this environment's tag, too
				}
				continue
			}
			if e.Repo != "" && !slices.Contains(repos, "") && !slices.Contains(repos, e.Repo) || b.place.env != "" && b.place.env != d.Env {
				continue
			}
			if b.place.service == "" || len(b.changes()) == 0 {
				return stop("", e) // may well be about this service
			}
			for _, c := range b.changes() {
				others[far(c)] = e
			}
		}
	}
	return "", nil
}

// relevant are the bumps about a service, and those that don't say whose they are:
// a Flux image automation can have any name.
func (i *images) relevant(service string) [][]*bumped {
	out, ok := i.byName[service]
	if !ok {
		for _, all := range i.bumps {
			var parts []*bumped
			for _, b := range all {
				if s := b.place.service; s == service || s == "" || b.event.Source == model.SourceFlux && !i.services[s] {
					parts = append(parts, b)
				}
			}
			if len(parts) > 0 {
				out = append(out, parts)
			}
		}
		i.byName[service] = out
	}
	return out
}

// version names what a deploy runs, and says what the name stands for.
func (i *images) version(d model.Event) (name, basis string) {
	if tag := i.tag(d); tag != "" {
		return tag, BasisImage
	}
	switch {
	case chart(d) != "":
		return d.Artifact, BasisChart
	case manifestsOnly(d), manifestsDigest(d) != "":
		if d.Artifact != "" {
			return d.Artifact, BasisManifests
		}
		return short(d.Ref), BasisManifests
	case d.Artifact != "":
		return d.Artifact, BasisImage
	case d.Ref != "":
		return short(d.Ref), BasisCommit
	}
	return "", BasisImage
}

// digest matches the revision of manifests that come from an OCI registry.
var digest = regexp.MustCompile(`@sha\d+:[0-9a-f]+$`)

// manifestsDigest tells manifests from an OCI registry apart where their commit isn't
// known, "" for other deploys. Environments can follow different tags of one artifact.
func manifestsDigest(d model.Event) string {
	if d.Source != model.SourceFlux {
		return ""
	}
	return digest.FindString(d.Artifact)
}

// same compares what two deploys run, by the best that is known of both.
func (i *images) same(a, b model.Event) (same bool, basis string) {
	nameA, basisA := i.version(a)
	nameB, basisB := i.version(b)
	if basisA == BasisImage && basisB == BasisImage {
		if nameA == nameB {
			return !otherChart(a, b) && sameImages(a, b), BasisImage
		}
		// A tag and the full name of an image.
		return manifestsOnly(a) != manifestsOnly(b) && sameTag(nameA, nameB), BasisImage
	}
	if chart(a) != "" && chart(b) != "" {
		return chartBuild(a) == chartBuild(b), BasisChart
	}
	if x, y := manifestsDigest(a), manifestsDigest(b); x != "" && y != "" {
		return x == y, BasisManifests
	}
	if manifestsOnly(a) && manifestsOnly(b) {
		return refsMatch(a.Ref, b.Ref), BasisManifests
	}
	if basisA == BasisImage {
		basisA = basisB
	}
	return nameA == nameB || a.Ref != "" && a.Ref == b.Ref, basisA
}

// otherImages lists the images that only one of two deploys brought, none when either
// doesn't say which it did. A release has more than the one that stands for it.
func otherImages(a, b model.Event) (onlyA, onlyB []string) {
	imagesA, imagesB := a.Artifacts(), b.Artifacts()
	if len(imagesA) == 0 || len(imagesB) == 0 {
		return nil, nil
	}
	only := func(images, others []string) []string {
		return slices.DeleteFunc(images, func(i string) bool { return slices.Contains(others, i) })
	}
	return only(slices.Clone(imagesA), imagesB), only(slices.Clone(imagesB), imagesA)
}

func sameImages(a, b model.Event) bool {
	onlyA, onlyB := otherImages(a, b)
	return len(onlyA)+len(onlyB) == 0
}

// apart names two deploys of one artifact by their other images.
func apart(a, b model.Event) (nameA, nameB string) {
	name := func(images []string, artifact string) string {
		if len(images) == 0 {
			return artifact
		}
		for n, i := range images {
			images[n] = i[strings.LastIndex(i, "/")+1:]
		}
		return strings.Join(images, ", ")
	}
	onlyA, onlyB := otherImages(a, b)
	return name(onlyA, a.Artifact), name(onlyB, b.Artifact)
}

// unsure reports whether two deploys brought one version of a chart, and may still run
// different images: pull requests set them for this service.
func (i *images) unsure(a, b model.Event) bool {
	same, basis := i.same(a, b)
	return same && basis == BasisChart && i.sets(a.Service)
}

// sets reports whether any merge or push set a tag for the service.
func (i *images) sets(service string) bool { return i.setter(service) != nil }

// setter is the latest merge or push that set a tag for the service, nil if none did.
func (i *images) setter(service string) *model.Event {
	if i == nil {
		return nil
	}
	for _, parts := range slices.Backward(i.relevant(service)) {
		for _, b := range parts {
			if b.place.service == service && len(b.changes()) > 0 {
				return b.event
			}
		}
	}
	return nil
}

// again reports whether a deploy brought what the one before it in the same place had
// brought already. Another commit counts as new unless both images are known.
func (i *images) again(d, before model.Event) bool {
	same, basis := i.same(d, before)
	return same && (basis != BasisChart || refsMatch(d.Ref, before.Ref))
}

// label is what to call a deploy's version where another one with the same chart may be
// named as well.
func (i *images) label(d model.Event) string { return cmp.Or(i.tag(d), labelOf(d)) }

// labelOf is label without knowing the image.
func labelOf(d model.Event) string {
	if chart(d) != "" && d.Ref != "" && !strings.Contains(d.Artifact, short(d.Ref)) {
		return versionOf(d) + ", commit " + short(d.Ref)
	}
	return versionOf(d)
}

// sameTag reports whether two tags, or the full names of images, mean one version. A
// digest decides if both have one, since a tag like "main" can move.
func sameTag(a, b string) bool {
	tagA, digestA := splitVersion(a)
	tagB, digestB := splitVersion(b)
	if digestA != "" && digestB != "" {
		return refsMatch(digestA, digestB)
	}
	return tagA != "" && tagA == tagB
}

// splitVersion takes a tag, a digest, both, or an image with either apart.
func splitVersion(s string) (tag, digest string) {
	if d, ok := strings.CutPrefix(s, "sha256:"); ok {
		return "", d
	}
	name, digest, _ := strings.Cut(s, "@sha256:")
	base := name[strings.LastIndex(name, "/")+1:]
	if _, tag, ok := strings.Cut(base, ":"); ok {
		return tag, digest
	}
	if base != name {
		return "", digest // an image without a tag
	}
	return name, digest
}

// ClusterVersion is what one of several clusters of an environment runs.
type ClusterVersion struct {
	Cluster string    `json:"cluster"`
	ID      string    `json:"id"` // of the deploy
	Version string    `json:"version"`
	TS      time.Time `json:"ts"`
}

// clusters lists what each cluster runs when they don't all run the same. deploys
// are the latest of one service in one environment, per cluster.
func (p *pending) clusters(deploys []model.Event) ([]ClusterVersion, error) {
	var named []model.Event
	differ := false
	for _, d := range deploys {
		if d.Cluster == "" {
			continue
		}
		if len(named) > 0 {
			same, _, err := p.same(named[0], d)
			if err != nil {
				return nil, err
			}
			differ = differ || !same
		}
		named = append(named, d)
	}
	if !differ {
		return nil, nil
	}
	out := make([]ClusterVersion, len(named))
	for n, d := range named {
		name, _ := p.img.version(d)
		out[n] = ClusterVersion{d.Cluster, d.ID, name, d.TS}
	}
	if !slices.ContainsFunc(out, func(c ClusterVersion) bool { return c.Version != out[0].Version }) {
		for n, d := range named {
			out[n].Version = versionOf(d) // one image, but not one chart
		}
	}
	return out, nil
}
