package poll

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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
	failing map[string]failing // by repo
	stopped string             // why the sweep ended early, "" if it didn't
}

type failing struct {
	since time.Time
	err   string // the newest one
}

// Failure is a repo that a sweep couldn't read.
type Failure struct {
	Repo string
	Err  error
}

// NewStatus returns an empty Status, for all pollers to share.
func NewStatus() *Status { return &Status{pollers: map[string]*pollerStatus{}} }

// Swept records a finished sweep and what failed in it; a repo may repeat.
func (s *Status) Swept(source string, every time.Duration, failed []Failure, now time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := &pollerStatus{every: every, failing: map[string]failing{}}
	for _, f := range failed {
		if Stops(f.Err) {
			next.stopped = f.Err.Error()
		}
		is := failing{now, f.Err.Error()}
		if was := s.pollers[source]; was != nil && was.failing[f.Repo].err != "" {
			is.since = was.failing[f.Repo].since
		}
		next.failing[f.Repo] = is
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
			return cmp.Or(p.failing[a].since.Compare(p.failing[b].since), cmp.Compare(a, b))
		})
		if len(h.Repos) > 0 {
			first := p.failing[h.Repos[0]]
			h.FailingSince, h.Error = first.since, cmp.Or(p.stopped, first.err)
		}
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b query.PollHealth) int { return cmp.Compare(a.Source, b.Source) })
	return out
}

// ErrorText is what an API's error reply says, in one short line. GitHub and
// GitLab wrap it in JSON; a proxy in between may answer with anything.
func ErrorText(body []byte) string {
	var reply struct {
		Message     json.RawMessage `json:"message"` // GitLab: text or an object
		Error       string          `json:"error"`
		Description string          `json:"error_description"`
	}
	var message string
	if json.Unmarshal(body, &reply) == nil {
		_ = json.Unmarshal(reply.Message, &message) // an object is shown as it came
	}
	text := cmp.Or(message, reply.Description, reply.Error, string(body))
	return fmt.Sprintf("%.200s", strings.Join(strings.Fields(text), " "))
}
