package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// heavyAtOnce is how many of the queries that read a whole period run at the same time. Each
// keeps it in memory: about 50 MB for 40,000 events. More of them at once aren't done sooner.
const heavyAtOnce = 2

var errNoTurn = errors.New("no turn")

// turns has a value for each query that runs.
type turns chan struct{}

func newTurns(atOnce int) turns { return make(turns, atOnce) }

// take waits for a turn. Whoever has got one calls done.
func (t turns) take(ctx context.Context) (done func(), err error) {
	select {
	case t <- struct{}{}:
		return func() { <-t }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %w", errNoTurn, ctx.Err())
	}
}

// only runs the handler when it is its turn. That ends before the client reads the answer,
// which can take as long as it likes.
func (t turns) only(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		done, err := t.take(r.Context())
		if err != nil {
			return // the client is gone
		}
		answer := answer{ResponseWriter: w, code: http.StatusOK}
		func() {
			defer done()
			h(&answer, r)
		}()
		w.WriteHeader(answer.code)
		_, _ = w.Write(answer.body.Bytes())
	})
}

// answer keeps what a handler writes. The headers go to the client's directly.
type answer struct {
	http.ResponseWriter
	code int
	body bytes.Buffer
}

func (a *answer) WriteHeader(code int)        { a.code = code }
func (a *answer) Write(b []byte) (int, error) { return a.body.Write(b) }

// inTurn is only for a part of the metrics.
func (s *Server) inTurn(read func(context.Context, time.Time) ([]prometheus.Collector, error)) func(context.Context, time.Time) ([]prometheus.Collector, error) {
	return func(ctx context.Context, now time.Time) ([]prometheus.Collector, error) {
		done, err := s.turns.take(ctx)
		if err != nil {
			return nil, err
		}
		defer done()
		return read(ctx, now)
	}
}
