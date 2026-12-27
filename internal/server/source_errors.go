package server

import (
	"cmp"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/store"
)

// sourceErrors counts the deliveries of each source that had one kind of problem,
// with the reason of the latest, so doctor can surface them: most senders keep an error to
// themselves. In-memory, and a source is forgotten after a day without one: it is
// a "recent health" signal, not an audit log.
type sourceErrors struct {
	mu sync.Mutex
	by map[string]*store.SourceError
}

const sourceErrorsKept = 24 * time.Hour

func newSourceErrors() *sourceErrors {
	return &sourceErrors{by: map[string]*store.SourceError{}}
}

// record takes only names wtc knows; a name out of a request could be anything.
func (t *sourceErrors) record(source, reason string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.by[source]
	if e == nil || now.Sub(e.LastAt) > sourceErrorsKept {
		e = &store.SourceError{Source: source}
		t.by[source] = e
	}
	e.Count++
	e.LastError = reason
	e.LastAt = now.UTC()
}

// snapshot returns a stable copy of the recent errors for the doctor report.
func (t *sourceErrors) snapshot(now time.Time) []store.SourceError {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []store.SourceError
	for _, e := range t.by {
		if now.Sub(e.LastAt) <= sourceErrorsKept {
			out = append(out, *e)
		}
	}
	slices.SortFunc(out, func(a, b store.SourceError) int { return cmp.Compare(a.Source, b.Source) })
	return out
}

// refuse turns a delivery away and remembers it for doctor.
func (s *Server) refuse(w http.ResponseWriter, source string, code int, reason string) {
	s.refused.record(source, reason, time.Now())
	metrics.Refused.WithLabelValues(source).Inc()
	s.writeError(w, code, reason)
}
