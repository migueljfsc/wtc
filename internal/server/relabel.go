package server

import (
	"context"
	"net/http"
	"time"

	"github.com/migueljfsc/wtc/internal/normalize"
)

// relabelWait is how long an edit of the rules waits for the stored events. There can be
// too many for one request; the rest follows without it.
const relabelWait = 2 * time.Second

// Relabel files the stored events under the current rules: these say how to read what
// the sources sent, whenever that was. Call it at startup, as the config file can have
// others than the last time. One run at a time, so the last one has the last rules.
func (s *Server) Relabel(ctx context.Context) {
	s.relabelling.Add(1)
	defer s.relabelling.Add(-1)
	s.labels.Lock()
	defer s.labels.Unlock()

	start := time.Now()
	run, err := s.store.Relabel(ctx, true, s.engine.Load().Relabel)
	switch {
	case ctx.Err() != nil: // the next start does it
		return
	case err != nil:
		s.log.Error("apply the rules to stored events", "error", err)
		return
	case run.Failed > 0:
		s.log.Error("apply the rules to stored events", "failed", run.Failed, "first", run.Err)
	}
	if run.Changed > 0 {
		s.log.Info("rules applied to stored events", "checked", run.Checked, "changed", run.Changed, "took", time.Since(start).Round(time.Millisecond))
	}
}

// relabelStored starts a Relabel and gives it a moment.
func (s *Server) relabelStored() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Relabel(s.running)
	}()
	select {
	case <-done:
	case <-time.After(s.relabelWait):
	}
}

// handlePreviewRules says what a rule set would change about the stored events.
func (s *Server) handlePreviewRules(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Rules []normalize.Rule `json:"rules"`
	}
	if !s.decodeBody(w, r, &body) {
		return
	}
	engine, err := normalize.NewEngine(body.Rules, normalize.WithOwnerResolver(s.ownerResolver))
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid rules: "+err.Error())
		return
	}
	run, err := s.store.Relabel(r.Context(), false, engine.Relabel)
	if err != nil {
		s.queryFailed(w, "preview rules", err)
		return
	}
	if run.Err != nil {
		s.writeError(w, http.StatusBadRequest, "these rules fail for some events: "+run.Err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, run)
}
