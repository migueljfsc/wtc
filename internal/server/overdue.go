package server

import (
	"context"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

// overdueEvery is how often WatchOverdue looks.
const overdueEvery = 5 * time.Minute

// heard remembers the latest delivery of each source, including the repeats that
// are never stored. After a restart, the stored events have to do.
type heard struct {
	mu   sync.Mutex
	last map[query.Stream]time.Time
}

func (h *heard) from(e *model.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last == nil {
		h.last = map[query.Stream]time.Time{}
	}
	h.last[query.Stream{Source: string(e.Source), Cluster: e.Cluster}] = time.Now().UTC()
}

func (h *heard) all() map[query.Stream]time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return maps.Clone(h.last)
}

func (s *Server) overdue(ctx context.Context, now time.Time, scope store.AggScope) (*query.OverdueReport, error) {
	return query.Overdue(ctx, s.store, s.commits(ctx), query.OverdueInput{
		Now: now, EnvOrder: s.configView.EnvOrder, Previews: s.previews, Ignore: s.overdueIgnore,
		Heard: s.heard.all(), Polled: s.polls.Health(), Scope: scope,
	})
}

func (s *Server) handleOverdue(w http.ResponseWriter, r *http.Request) {
	report, err := s.overdue(r.Context(), time.Now().UTC(), scopeSvcOwner(r))
	if err != nil {
		s.queryFailed(w, "overdue", err)
		return
	}
	s.writeJSON(w, http.StatusOK, report)
}

// WatchOverdue calls send once for each thing that becomes overdue, until ctx is
// cancelled.
func (s *Server) WatchOverdue(ctx context.Context, send func(query.OverdueItem)) {
	news := overdueNews{since: time.Now().UTC(), sent: map[string]time.Time{}}
	ticker := time.NewTicker(overdueEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			done, err := s.turns.take(ctx)
			if err != nil {
				return
			}
			report, err := s.overdue(ctx, time.Now().UTC(), store.AggScope{})
			done()
			if err != nil {
				s.log.Error("overdue: check failed", "error", err)
				continue
			}
			for _, i := range news.pick(report) {
				send(i)
			}
		}
	}
}

// overdueNews tells new items from known ones. Whatever became overdue before the
// server started was either sent back then or is old news.
type overdueNews struct {
	since time.Time
	sent  map[string]time.Time // item key → last listed
}

func (n *overdueNews) pick(r *query.OverdueReport) []query.OverdueItem {
	var out []query.OverdueItem
	for _, i := range r.Items {
		listed, known := n.sent[i.Key]
		known = known && !i.Since.After(listed) // or else it was over in between
		if !known && !i.Due.Before(n.since) {
			out = append(out, i)
		}
		if known || !i.Due.Before(n.since) {
			n.sent[i.Key] = r.AsOf
		}
	}
	// An item can drop off the list and come back; a day later it's news again.
	maps.DeleteFunc(n.sent, func(_ string, listed time.Time) bool { return r.AsOf.Sub(listed) > 24*time.Hour })
	return out
}
