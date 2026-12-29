package server

import (
	"fmt"
	"net/http"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// ResolveRequest says that an alert is over.
type ResolveRequest struct {
	At    time.Time `json:"at,omitzero"` // when it ended; left out if nobody knows
	Actor string    `json:"actor,omitempty"`
}

// ResolveResponse is the alert as it is now.
type ResolveResponse struct {
	Resolved bool        `json:"resolved"` // false if it was over before
	Event    model.Event `json:"event"`
}

// handleResolve ends an alert that nobody reported the end of. If its source has more to
// say about it later, that counts.
func (s *Server) handleResolve(w http.ResponseWriter, r *http.Request) {
	var req ResolveRequest
	if !s.decodeBody(w, r, &req) {
		return
	}
	alert, ok := s.eventByID(w, r, r.PathValue("id"))
	switch {
	case !ok:
		return
	case alert.Kind != model.KindAlert:
		s.writeError(w, http.StatusBadRequest, fmt.Sprintf("%s is a %s, not an alert", alert.ID, alert.Kind))
		return
	case alert.Status != model.StatusStarted:
		s.writeJSON(w, http.StatusOK, ResolveResponse{Event: *alert})
		return
	case !req.At.IsZero() && req.At.Before(alert.TS):
		s.writeError(w, http.StatusBadRequest, "at is before the alert began, "+model.FormatTS(alert.TS))
		return
	case req.At.After(time.Now()):
		s.writeError(w, http.StatusBadRequest, "at is in the future")
		return
	}
	alert.EndByHand(req.Actor, req.At)
	normalize.RedactEvent(alert)
	update := *alert
	update.ID = model.NewID() // it is stored as another report on the same alert
	if _, _, ok := s.storeEvent(w, r, string(alert.Source), &update); ok {
		s.writeJSON(w, http.StatusOK, ResolveResponse{Resolved: true, Event: *alert})
	}
}
