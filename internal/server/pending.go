package server

import (
	"net/http"
	"time"

	"github.com/migueljfsc/wtc/internal/query"
)

// PendingResponse is a report plus its text for a pull request, so every client
// pastes the same one.
type PendingResponse struct {
	query.PendingReport
	Markdown string `json:"markdown"`
}

func (s *Server) handlePending(w http.ResponseWriter, r *http.Request) {
	from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	if from == "" || to == "" || from == to {
		s.writeError(w, http.StatusBadRequest, "pending needs two distinct envs: ?from=staging&to=prod")
		return
	}
	at, ok := s.timeParam(w, r, "at", time.Time{}) // zero: now
	if !ok {
		return
	}
	report, err := query.Pending(r.Context(), s.store, s.tags.Load(), query.PendingInput{
		From: from, To: to, At: at, Now: time.Now().UTC(), Scope: scopeSvcOwner(r), Migrations: s.migrations,
	})
	if err != nil {
		s.queryFailed(w, "pending", err)
		return
	}
	s.writeJSON(w, http.StatusOK, PendingResponse{*report, report.Markdown()})
}
