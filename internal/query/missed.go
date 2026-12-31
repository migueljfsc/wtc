package query

import (
	"context"
	"slices"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// Between are the commits of a repo that came after one, up to another.
type Between struct {
	line    *lineage
	commits []*node
}

// CommitsBetween reads them from the ledger. It returns nil as long as nobody has told of the
// later one, and none if it isn't known where to begin.
func CommitsBetween(ctx context.Context, st *store.Store, after, upTo string) (*Between, error) {
	kinds := []model.Kind{model.KindMerge, model.KindPush}
	ends, err := st.EventsByShortRefs(ctx, slices.DeleteFunc([]string{short(after), short(upTo)}, func(ref string) bool { return ref == "" }), kinds)
	if err != nil {
		return nil, err
	}
	b := &Between{line: newLineage()}
	for _, e := range ends {
		b.line.learn(e)
	}
	first, last := b.line.commits[short(after)], b.line.commits[short(upTo)]
	switch {
	case last == nil:
		return nil, nil
	case first == nil || first.repo != last.repo:
		return b, nil // nobody can tell what came between them
	}
	window, err := st.RepoEventsInWindow(ctx, last.repo, first.at, last.at, kinds)
	if err != nil {
		return nil, err
	}
	for _, e := range window {
		b.line.learn(e)
	}
	before, until := b.line.holds(first.sha), b.line.holds(last.sha)
	if before.upTo < 0 {
		return b, nil
	}
	for _, n := range b.line.commits {
		if until.has(n) && !before.has(n) {
			b.commits = append(b.commits, n)
		}
	}
	return b, nil
}

// Missing tells when the latest of them was made that changes what runs in the place of a
// deploy, which doesn't have it. Zero if there is none. The service can have aliases.
func (b *Between) Missing(d model.Event, aliases ...string) (at time.Time) {
	if d.Env == "" || d.Service == "" {
		return at
	}
	_, manifests := d.ChartFromGit()
	if manifests == "" {
		manifests = d.Ref
	}
	for _, n := range b.commits {
		for _, e := range n.told {
			here := slices.ContainsFunc(e.Everywhere(), func(p model.Place) bool {
				return p.Env == d.Env && (p.Service == d.Service || p.Service != "" && slices.Contains(aliases, p.Service)) && (p.Cluster == "" || p.Cluster == d.Cluster)
			})
			if here && n.at.After(at) && !b.line.within(n.sha, short(manifests)) {
				at = n.at
			}
		}
	}
	return at
}
