package server

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// Query parameters of the read endpoints. The parsers that can fail answer 400
// themselves and return ok=false.

const (
	// defaultStatsWindow is how far back the dashboard aggregations look when the
	// caller does not pass ?since=.
	defaultStatsWindow   = 30 * 24 * time.Hour
	defaultHandoffWindow = 7 * 24 * time.Hour
)

// csv splits a comma-separated query value into trimmed, non-empty parts.
func csv(v string) []string {
	var out []string
	for p := range strings.SplitSeq(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// timeParam reads an RFC3339 instant, def when absent.
func (s *Server) timeParam(w http.ResponseWriter, r *http.Request, key string, def time.Time) (time.Time, bool) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def, true
	}
	ts, err := model.ParseTS(v)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, key+": "+err.Error())
		return time.Time{}, false
	}
	return ts, true
}

// periodParams reads ?since= and ?until=.
func (s *Server) periodParams(w http.ResponseWriter, r *http.Request, defSince, defUntil time.Time) (since, until time.Time, ok bool) {
	if since, ok = s.timeParam(w, r, "since", defSince); !ok {
		return
	}
	until, ok = s.timeParam(w, r, "until", defUntil)
	return
}

// statsWindow is periodParams defaulting to the last defaultStatsWindow.
func (s *Server) statsWindow(w http.ResponseWriter, r *http.Request) (since, until time.Time, ok bool) {
	now := time.Now().UTC()
	return s.periodParams(w, r, now.Add(-defaultStatsWindow), now)
}

// windowParam reads ?window=, a positive duration.
func (s *Server) windowParam(w http.ResponseWriter, r *http.Request, def time.Duration) (time.Duration, bool) {
	v := r.URL.Query().Get("window")
	if v == "" {
		return def, true
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		s.writeError(w, http.StatusBadRequest, "window must be a positive duration like 60m")
		return 0, false
	}
	return d, true
}

// flagParam reads a boolean, false when absent.
func (s *Server) flagParam(w http.ResponseWriter, r *http.Request, key string) (on, ok bool) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return false, true
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, key+" must be true or false")
		return false, false
	}
	return on, true
}

// limitParam reads ?limit=, def when absent.
func (s *Server) limitParam(w http.ResponseWriter, r *http.Request, def int) (int, bool) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		s.writeError(w, http.StatusBadRequest, "limit must be a positive integer")
		return 0, false
	}
	return n, true
}

// eventFilter reads the filters /events, /export and /feed share. Every facet
// takes a comma-separated list.
func (s *Server) eventFilter(w http.ResponseWriter, r *http.Request) (store.Filter, bool) {
	since, until, ok := s.periodParams(w, r, time.Time{}, time.Time{})
	if !ok {
		return store.Filter{}, false
	}
	q := r.URL.Query()
	return store.Filter{
		Sources:  csv(q.Get("source")),
		Envs:     csv(q.Get("env")),
		Clusters: csv(q.Get("cluster")),
		Services: csv(q.Get("service")),
		Repos:    csv(q.Get("repo")),
		Owners:   csv(q.Get("owner")),
		Kinds:    csv(q.Get("kind")),
		Statuses: csv(q.Get("status")),
		Actors:   csv(q.Get("actor")),
		Refs:     csv(q.Get("ref")),
		Query:    q.Get("q"),
		Since:    since,
		Until:    until,
	}, true
}

// scopeFrom reads the global scope facets (env/cluster/service/owner) shared by
// the dashboard, changesets and DORA endpoints.
func scopeFrom(r *http.Request) store.AggScope {
	q := r.URL.Query()
	return store.AggScope{
		Envs:     csv(q.Get("env")),
		Clusters: csv(q.Get("cluster")),
		Services: csv(q.Get("service")),
		Owners:   csv(q.Get("owner")),
	}
}

// scopeSvcOwner reads only service/owner — for diff/matrix, where env is the
// comparison axis (columns), not a scope filter.
func scopeSvcOwner(r *http.Request) store.AggScope {
	scope := scopeFrom(r)
	return store.AggScope{Services: scope.Services, Owners: scope.Owners}
}
