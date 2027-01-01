package query

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// Needed returns the ids of the events that say how things are, for retention to keep
// although they happened before a moment: what still runs, is broken or fires, which commit
// Flux has got to, and the merges and pushes that tell which images the deploys since then brought.
func Needed(ctx context.Context, st *store.Store, before time.Time) (map[string]bool, error) {
	standing, err := st.Standing(ctx, time.Time{})
	if err != nil {
		return nil, err
	}
	deploys, err := st.EventsInWindow(ctx, before, time.Time{}, model.DeployKinds)
	if err != nil {
		return nil, err
	}
	firing, err := st.Firing(ctx)
	if err != nil {
		return nil, err
	}
	applied, err := st.LatestApplied(ctx)
	if err != nil {
		return nil, err
	}
	needed := map[string]bool{}
	for _, e := range slices.Concat(firing, applied) {
		needed[e.ID] = true
	}
	for _, e := range standing {
		needed[e.ID] = true
		if e.TS.Before(before) {
			deploys = append(deploys, e)
		}
	}

	img, err := imagesAmong(ctx, st, deploys, time.Time{})
	if err != nil || img == nil {
		return needed, err
	}
	img.needed = needed
	for _, d := range deploys {
		img.need(d)
	}
	for _, d := range standing {
		img.needNext(d)
	}
	return needed, nil
}

// need notes what it takes to tell the image of a deploy.
func (i *images) need(d model.Event) {
	if manifestsOnly(d) {
		for _, ref := range madeOf(d) {
			for _, e := range i.commits(ref) {
				i.needed[e.ID] = true
			}
		}
		i.of(d)
	}
	if e := i.setter(d.Service); e != nil {
		i.needed[e.ID] = true
	}
}

// needNext notes what tells the image of the next deploy in the same place, if nobody
// sets another one until then.
func (i *images) needNext(d model.Event) {
	if !manifestsOnly(d) {
		return
	}
	refs := madeOf(d)
	_, repo := i.merged(refs[0])
	repos := []string{cmp.Or(d.Repo, repo)}
	if at, chart := i.merged(refs[len(refs)-1]); !at.IsZero() {
		repos = append(repos, chart)
	}
	i.nearest(slices.Backward(i.relevant(d.Service)), d, repos, introduced, replaced)
}
