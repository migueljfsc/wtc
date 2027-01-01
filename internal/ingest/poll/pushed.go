package poll

import (
	"context"
	"fmt"

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// EnrichPushed adds to the commits of a page of the default branch, newest first, what they
// did to files, unless a pull request tells that. Those that came with a merge are in the
// one that it made. whole is false when another try may find more.
func (p *Poller) EnrichPushed(ctx context.Context, q Query, page []normalize.EventFacts, read func(sha string) (enrich.Change, error)) (whole bool, err error) {
	bySHA := map[string]*normalize.EventFacts{}
	for i := range page {
		bySHA[page[i].Event.Ref] = &page[i]
	}
	if q.Page == 1 && len(page) > 0 {
		p.onBranch = page[0].Event.Ref
	}
	var on []*normalize.EventFacts
	var refs []string
	for c := bySHA[p.onBranch]; c != nil; c = bySHA[p.onBranch] {
		delete(bySHA, p.onBranch)
		on, refs, p.onBranch = append(on, c), append(refs, c.Event.Ref[:min(len(c.Event.Ref), store.ShortRefLen)]), ""
		if len(c.Facts.Parents) > 0 {
			p.onBranch = c.Facts.Parents[0]
		}
	}
	merges, err := p.Store.EventsByShortRefs(ctx, refs, []model.Kind{model.KindMerge})
	if err != nil {
		return false, fmt.Errorf("merges among the commits: %w", err)
	}
	merged := map[string]bool{}
	for _, m := range merges {
		merged[m.Ref] = true
	}
	whole = true
	for _, c := range on {
		if merged[c.Event.Ref] {
			continue
		}
		// Failing to read the files degrades to an event without them, never a drop.
		if err := p.Enrich(c, c.Event.DedupKey, func() (enrich.Change, error) { return read(c.Event.Ref) }); err != nil {
			if Stops(err) {
				return false, err // all of it comes again after the wait
			}
			whole = false
			p.Log.Error("files of a commit", "commit", c.Event.DedupKey, "error", err)
		}
	}
	return whole, nil
}
