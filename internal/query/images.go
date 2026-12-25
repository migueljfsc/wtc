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

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/model"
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
	bumps    []model.Event             // merges and pushes that set tags, oldest first
	about    map[string][]model.Event  // by short sha
	services set                       // names that deploys are known by
	byName   map[string][]*model.Event // the bumps that matter to a service
	found    map[imageKey]image
}

type imageKey struct{ service, env, ref string }

type image struct {
	tag   string
	since time.Time // when it was set, zero when that isn't known
	by    string    // the commit that set it, likewise
}

// imagesFor looks up what it takes to tell the images of deploys.
func imagesFor(ctx context.Context, st *store.Store, deploys []model.Event, until time.Time) (*images, error) {
	refs := set{}
	for _, d := range deploys {
		if manifestsOnly(d) {
			refs.add(short(d.Ref))
		}
	}
	if len(refs) == 0 {
		return nil, nil
	}
	about, err := st.EventsByShortRefs(ctx, refs.sorted(), append([]model.Kind{model.KindDeploy}, commitKinds...))
	if err != nil {
		return nil, err
	}
	return newImages(ctx, st, append(about, deploys...), until)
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
		if e.Kind == model.KindDeploy && manifestsOnly(e) && !known[short(e.Ref)] {
			missing.add(short(e.Ref))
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
	i := &images{about: map[string][]model.Event{}, services: set{}, byName: map[string][]*model.Event{}, found: map[imageKey]image{}}
	gitops := false
	for _, e := range events {
		if e.Kind == model.KindDeploy {
			i.services.add(e.Service)
			gitops = gitops || manifestsOnly(e)
		}
		if e.Ref != "" {
			i.about[short(e.Ref)] = append(i.about[short(e.Ref)], e)
		}
	}
	if !gitops {
		return nil, nil
	}
	var err error
	i.bumps, err = st.ImageBumps(ctx, until)
	return i, err
}

// manifestsOnly reports whether a deploy names nothing but the commit of its
// manifests.
func manifestsOnly(d model.Event) bool {
	return (d.Source == model.SourceFlux || d.Source == model.SourceArgoCD) && d.Artifact == "" && hexRef.MatchString(d.Ref)
}

// tag is the image tag a deploy runs, "" when it can't be told.
func (i *images) tag(d model.Event) string { return i.of(d).tag }

func (i *images) of(d model.Event) image {
	if i == nil || !manifestsOnly(d) || d.Service == "" || d.Env == "" {
		return image{}
	}
	key := imageKey{d.Service, d.Env, d.Ref}
	img, ok := i.found[key]
	if !ok {
		img = i.find(d)
		i.found[key] = img
	}
	return img
}

func (i *images) find(d model.Event) image {
	// The commit's place in history. The deploy can be much younger, when it goes
	// back to an old commit.
	var at time.Time
	repo := d.Repo
	for _, e := range i.about[short(d.Ref)] {
		if (e.Kind == model.KindMerge || e.Kind == model.KindPush) && refsMatch(e.Ref, d.Ref) {
			if e.TS.After(at) {
				at = e.TS
			}
			repo = cmp.Or(repo, e.Repo)
		}
	}
	if at.IsZero() {
		return image{} // commits get there that wtc doesn't hear of, perhaps with other tags
	}

	bumps := i.relevant(d.Service)
	next := sort.Search(len(bumps), func(n int) bool { return bumps[n].TS.After(at) })
	introduced := func(c enrich.ImageBump) string { return c.New }
	replaced := func(c enrich.ImageBump) string { return c.Old }
	if tag, b := nearest(slices.Backward(bumps[:next]), d, repo, introduced, replaced); tag != "" {
		return image{tag, b.TS, b.Ref}
	}
	tag, _ := nearest(slices.All(bumps[next:]), d, repo, replaced, introduced)
	return image{tag: tag}
}

// nearest goes through bumps until one is about the deploy's service and environment.
// It returns the tag on the near side of it, "" when another one may have come between.
func nearest(bumps iter.Seq2[int, *model.Event], d model.Event, repo string, near, far func(enrich.ImageBump) string) (string, *model.Event) {
	others := set{} // tags that something with another name moved on to or from
	for _, b := range bumps {
		tags, files := set{}, set{}
		changes := imageBumps(b.Payload)
		for _, c := range changes {
			tags.add(near(c))
			files.add(c.File)
		}
		switch {
		case b.Service != d.Service:
			if b.Repo != "" && repo != "" && b.Repo != repo || b.Env != "" && b.Env != d.Env {
				continue
			}
			if b.Service == "" || len(changes) == 0 {
				return "", b // may well be about this service
			}
			for _, c := range changes {
				others.add(far(c))
			}
		case b.Env == d.Env:
			if len(tags) != 1 || others[near(changes[0])] {
				return "", b
			}
			return near(changes[0]), b
		case b.Env == "" || len(files) > 1:
			return "", b // it may have changed this environment's tag, too
		}
	}
	return "", nil
}

// relevant are the bumps about a service, and those that don't say whose they are:
// a Flux image automation can have any name.
func (i *images) relevant(service string) []*model.Event {
	out, ok := i.byName[service]
	if !ok {
		for n := range i.bumps {
			b := &i.bumps[n]
			if b.Service == service || b.Service == "" || b.Source == model.SourceFlux && !i.services[b.Service] {
				out = append(out, b)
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
	case manifestsOnly(d), d.Source == model.SourceFlux && digest.MatchString(d.Artifact):
		if d.Artifact != "" {
			return d.Artifact, BasisManifests
		}
		return short(d.Ref), BasisManifests
	case d.Source == model.SourceFlux && strings.Contains(d.Artifact, "@"):
		return d.Artifact, BasisChart
	case d.Artifact != "":
		return d.Artifact, BasisImage
	case d.Ref != "":
		return short(d.Ref), BasisCommit
	}
	return "", BasisImage
}

// digest matches the revision of manifests that come from an OCI registry.
var digest = regexp.MustCompile(`@sha\d+:[0-9a-f]+$`)

// same compares what two deploys run, by the best that is known of both.
func (i *images) same(a, b model.Event) (same bool, basis string) {
	nameA, basisA := i.version(a)
	nameB, basisB := i.version(b)
	if basisA == BasisImage && basisB == BasisImage {
		if nameA == nameB {
			return true, BasisImage
		}
		// A tag and the full name of an image.
		return manifestsOnly(a) != manifestsOnly(b) && tagName(nameA) == tagName(nameB), BasisImage
	}
	if manifestsOnly(a) && manifestsOnly(b) {
		return refsMatch(a.Ref, b.Ref), BasisManifests
	}
	if basisA == BasisImage {
		basisA = basisB
	}
	return nameA == nameB || a.Ref != "" && a.Ref == b.Ref, basisA
}

func tagName(image string) string {
	return versionOf(model.Event{Artifact: strings.TrimPrefix(image, ":")})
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
func (i *images) clusters(deploys []model.Event) []ClusterVersion {
	var named []model.Event
	differ := false
	for _, d := range deploys {
		if d.Cluster == "" {
			continue
		}
		if len(named) > 0 {
			same, _ := i.same(named[0], d)
			differ = differ || !same
		}
		named = append(named, d)
	}
	if !differ {
		return nil
	}
	out := make([]ClusterVersion, len(named))
	for n, d := range named {
		name, _ := i.version(d)
		out[n] = ClusterVersion{d.Cluster, d.ID, name, d.TS}
	}
	return out
}
