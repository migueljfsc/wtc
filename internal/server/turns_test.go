package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// The queries that read a whole period keep it in memory, so only a few of them run at a time.
func TestHeavyQueriesTakeTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newTurns(2)
		var mu sync.Mutex
		running, most, served := 0, 0, 0
		count := func(more int) {
			mu.Lock()
			defer mu.Unlock()
			running += more
			most = max(most, running)
			served += max(0, -more)
		}
		next := make(chan struct{})
		h := q.only(func(http.ResponseWriter, *http.Request) {
			count(1)
			<-next
			count(-1)
		})
		get := func(ctx context.Context) {
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))
		}
		for range 4 {
			go get(t.Context())
		}
		synctest.Wait()
		if running != 2 {
			t.Errorf("%d run, want 2", running)
		}

		// Whoever left doesn't get a turn.
		gone, leave := context.WithCancel(t.Context())
		left := false
		go func() { get(gone); left = true }()
		synctest.Wait()
		leave()
		synctest.Wait()
		if !left {
			t.Error("a request that was cancelled still waits")
		}

		for range 4 {
			next <- struct{}{}
			synctest.Wait()
		}
		if most != 2 || served != 4 || running != 0 {
			t.Errorf("%d at once, %d served, %d left over", most, served, running)
		}
	})
}

func TestHeavyRoutes(t *testing.T) {
	srv, h := newAccessServer(t)
	for range cap(srv.turns) {
		srv.turns <- struct{}{} // others have them all
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for path, heavy := range map[string]bool{
		"/changesets": true, "/dora": true, "/overdue": true, "/pending?from=dev&to=prod": true, "/handoff": true,
		"/events": false, "/facets": false, "/matrix": false, "/version": false,
	} {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1"+path, nil)
		req.Header.Set("Authorization", "Bearer "+readToken)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if waited := w.Body.Len() == 0; waited != heavy {
			t.Errorf("%s: waited %t, want %t: %s", path, waited, heavy, w.Body)
		}
	}
}

// Metrics ask the same questions as the portal does.
func TestHeavyMetricsTakeTurns(t *testing.T) {
	srv, _ := newAccessServer(t)
	for range cap(srv.turns) {
		srv.turns <- struct{}{}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	heavy := map[string]bool{"pending": true, "overdue": true, "dora": true}
	for _, part := range srv.reports() {
		if _, err := part.try(ctx, time.Now()); errors.Is(err, errNoTurn) != heavy[part.name] {
			t.Errorf("%s: %v", part.name, err)
		}
	}
}

// The turn is over once the answer is there, however slowly the client reads it.
func TestSlowReaderTakesNoTurn(t *testing.T) {
	q := newTurns(1)
	w := reader{httptest.NewRecorder(), func() {
		if len(q) != 0 {
			t.Error("it still has its turn")
		}
	}}
	q.only(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("tea"))
	}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusTeapot || w.Body.String() != "tea" || w.Header().Get("Content-Type") != "text/plain" {
		t.Errorf("%d %q %v", w.Code, w.Body, w.Header())
	}
}

type reader struct {
	*httptest.ResponseRecorder
	reads func()
}

func (r reader) Write(b []byte) (int, error) { r.reads(); return r.ResponseRecorder.Write(b) }
