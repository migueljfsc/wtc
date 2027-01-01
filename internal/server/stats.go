package server

import (
	"cmp"
	"errors"
	"net/http"
	"time"

	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

func (s *Server) handleStatsActivity(w http.ResponseWriter, r *http.Request) {
	since, until, ok := s.statsWindow(w, r)
	if !ok {
		return
	}
	bucket := cmp.Or(r.URL.Query().Get("bucket"), "day")
	report, err := s.store.ActivityStats(r.Context(), since, until, bucket, scopeFrom(r))
	if errors.Is(err, store.ErrInvalidBucket) {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		s.queryFailed(w, "activity stats", err)
		return
	}
	s.writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleStatsDeploys(w http.ResponseWriter, r *http.Request) {
	since, until, ok := s.statsWindow(w, r)
	if !ok {
		return
	}
	report, err := s.store.DeployStats(r.Context(), since, until, scopeFrom(r))
	if err != nil {
		s.queryFailed(w, "deploy stats", err)
		return
	}
	s.writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleFacets(w http.ResponseWriter, r *http.Request) {
	facets, err := s.store.Facets(r.Context(), s.previews)
	if err != nil {
		s.queryFailed(w, "facets", err)
		return
	}
	s.writeJSON(w, http.StatusOK, facets)
}

// handleMatrix returns the services × environments current-deploy grid. The
// optional ?envs= is an ordered comma-separated column list; omitted => the
// all that are no previews.
func (s *Server) handleMatrix(w http.ResponseWriter, r *http.Request) {
	at, ok := s.timeParam(w, r, "at", time.Time{})
	if !ok {
		return
	}
	matrix, err := query.VersionMatrix(r.Context(), s.store, s.commits(r.Context()), csv(r.URL.Query().Get("envs")), at, scopeSvcOwner(r), s.previews)
	if err != nil {
		s.queryFailed(w, "matrix", err)
		return
	}
	s.writeJSON(w, http.StatusOK, matrix)
}
