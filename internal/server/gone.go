package server

import (
	"cmp"
	"net/http"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

// GoneRequest says what is gone: what matches all the lists that aren't empty.
type GoneRequest struct {
	Envs     []string `json:"envs,omitempty"`
	Clusters []string `json:"clusters,omitempty"`
	Services []string `json:"services,omitempty"`
	Title    string   `json:"title,omitempty"` // default: "environment old is gone"
	Actor    string   `json:"actor,omitempty"`
}

// GoneResponse is what is gone, or would be.
type GoneResponse struct {
	ID string `json:"id,omitempty"` // of the recorded event, "" if none was
	query.GoneReport
}

// handleGone tells what would be gone, and records nothing.
func (s *Server) handleGone(w http.ResponseWriter, r *http.Request) {
	if report := s.gone(w, r, scopeFrom(r)); report != nil {
		s.writeJSON(w, http.StatusOK, GoneResponse{GoneReport: *report})
	}
}

// handlePostGone records that something is gone, unless nothing is there. So a request that
// is repeated records nothing more.
func (s *Server) handlePostGone(w http.ResponseWriter, r *http.Request) {
	var req GoneRequest
	if !s.decodeBody(w, r, &req) {
		return
	}
	names := func(list []string) []string { return csv(strings.Join(list, ",")) }
	report := s.gone(w, r, store.AggScope{Envs: names(req.Envs), Clusters: names(req.Clusters), Services: names(req.Services)})
	if report == nil {
		return
	}
	if len(report.Items) == 0 {
		s.writeJSON(w, http.StatusOK, GoneResponse{GoneReport: *report})
		return
	}
	report.Title = cmp.Or(req.Title, report.Title)
	ev := report.Event()
	ev.ID, ev.TS, ev.IngestedAt = model.NewID(), time.Now().UTC(), time.Now().UTC()
	ev.Source, ev.Actor, ev.DedupKey = model.SourceManual, req.Actor, generic.LocalKey+ev.ID
	normalize.RedactEvent(&ev)
	report.Title = ev.Title
	if id, _, ok := s.storeEvent(w, r, string(ev.Source), &ev); ok {
		s.writeJSON(w, http.StatusCreated, GoneResponse{ID: id, GoneReport: *report})
	}
}

// gone finds what is in the scope, or answers the request and returns nil.
func (s *Server) gone(w http.ResponseWriter, r *http.Request, scope store.AggScope) *query.GoneReport {
	if len(scope.Envs)+len(scope.Clusters)+len(scope.Services) == 0 {
		s.writeError(w, http.StatusBadRequest, "say what is gone: an env, a cluster or a service")
		return nil
	}
	report, err := query.Gone(r.Context(), s.store, scope)
	if err != nil {
		s.queryFailed(w, "gone", err)
		return nil
	}
	return report
}
