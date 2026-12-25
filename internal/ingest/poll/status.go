package poll

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"github.com/migueljfsc/wtc/internal/query"
)

// Status remembers how the last sweep of each poller went. In memory only: every
// poller sweeps right after a start. A nil Status forgets everything.
type Status struct {
	mu      sync.Mutex
	pollers map[string]*pollerStatus
}

type pollerStatus struct {
	every   time.Duration
	failing map[string]time.Time // repo → since when
}

// NewStatus returns an empty Status, for all pollers to share.
func NewStatus() *Status { return &Status{pollers: map[string]*pollerStatus{}} }

// Swept records a finished sweep and the repos that failed in it, which may repeat.
func (s *Status) Swept(source string, every time.Duration, failed []string, now time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := &pollerStatus{every: every, failing: map[string]time.Time{}}
	for _, repo := range failed {
		next.failing[repo] = now
		if was := s.pollers[source]; was != nil && !was.failing[repo].IsZero() {
			next.failing[repo] = was.failing[repo]
		}
	}
	s.pollers[source] = next
}

// Health reports every poller, with the repos that have failed the longest first.
func (s *Status) Health() []query.PollHealth {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []query.PollHealth{}
	for source, p := range s.pollers {
		h := query.PollHealth{Source: source, Every: p.every}
		for repo := range p.failing {
			h.Repos = append(h.Repos, repo)
		}
		slices.SortFunc(h.Repos, func(a, b string) int {
			return cmp.Or(p.failing[a].Compare(p.failing[b]), cmp.Compare(a, b))
		})
		if len(h.Repos) > 0 {
			h.FailingSince = p.failing[h.Repos[0]]
		}
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b query.PollHealth) int { return cmp.Compare(a.Source, b.Source) })
	return out
}
