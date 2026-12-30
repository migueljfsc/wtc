package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleAuthVerify lets the portal validate a bearer token without a
// side-effecting call: reaching this handler means requireAccess already
// accepted the token, so a 200 confirms it, a 401 rejects it. read_only tells the
// portal to leave out what the token may not do.
func (s *Server) handleAuthVerify(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]bool{
		"ok":        true,
		"read_only": s.tokenAccess(bearerToken(r)) < fullAccess,
	})
}

// VersionResponse is the /api/v1/version payload (portal Settings tab).
type VersionResponse struct {
	Version string `json:"version"`
}

// handleVersion reports the build-stamped binary version. Bearer-authed like
// the rest of the API — version strings fingerprint deployments, so they are
// not public.
func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, VersionResponse{Version: s.version})
}

func (s *Server) handleIngestGeneric(w http.ResponseWriter, r *http.Request) {
	var req generic.Request
	if !s.decodeBody(w, r, &req) {
		return
	}
	ev, err := req.ToEvent(time.Now())
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Owner is a catalog stamp, not payload inference, so it applies even on
	// this operator-owned path (which skips the rules engine) — service is
	// caller-provided here. Mirrors how redaction runs on every ingest path.
	if s.ownerResolver != nil && ev.Owner == "" {
		ev.Owner = s.ownerResolver(ev.Service, ev.Repo)
	}
	// Redaction before storage — hard rule, every ingest path.
	normalize.RedactEvent(ev)

	if ev.Kind == model.KindSchemaChange {
		// Two replicas that fail at the same time must not both find the ledger unaware.
		s.retrying.Lock()
		defer s.retrying.Unlock()
	}
	switch id, err := s.countRetry(r.Context(), ev); {
	case err != nil:
		s.log.Error("ingest", "source", ev.Source, "error", err)
		s.writeError(w, http.StatusInternalServerError, "storage error")
		return
	case id != "":
		s.writeStored(w, id, true)
		return
	}
	if id, deduped, ok := s.storeEvent(w, r, string(ev.Source), ev); ok {
		if object := ev.ManagedBy(); object != "" {
			s.fluxSuppressor.ForgetObject(object) // its next reconcile undoes this, and only says that it finished
		}
		s.writeStored(w, id, deduped)
	}
}

// queryFailed answers for a read that failed on our side.
func (s *Server) queryFailed(w http.ResponseWriter, what string, err error) {
	if errors.Is(err, context.Canceled) { // the client left, or the server is stopping
		s.log.Debug(what, "error", err)
		s.writeError(w, http.StatusServiceUnavailable, "request canceled")
		return
	}
	s.log.Error(what, "error", err)
	s.writeError(w, http.StatusInternalServerError, "query error")
}

func (s *Server) handleWhere(w http.ResponseWriter, r *http.Request) {
	report, err := query.Where(r.Context(), s.store, s.tags.Load(), r.PathValue("ref"), s.previews)
	if err != nil { // an unresolvable ref is an empty journey, not an error
		s.queryFailed(w, "where", err)
		return
	}
	report.SortEnvs(s.configView.EnvOrder)
	s.writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	a, b := r.URL.Query().Get("a"), r.URL.Query().Get("b")
	if a == "" || b == "" || a == b {
		s.writeError(w, http.StatusBadRequest, "diff needs two distinct envs: ?a=staging&b=prod")
		return
	}
	at, ok := s.timeParam(w, r, "at", time.Time{}) // zero: now
	if !ok {
		return
	}
	report, err := query.Diff(r.Context(), s.store, a, b, at, scopeSvcOwner(r))
	if err != nil {
		s.queryFailed(w, "diff", err)
		return
	}
	s.writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleHandoff(w http.ResponseWriter, r *http.Request) {
	since, ok := s.timeParam(w, r, "since", time.Now().Add(-defaultHandoffWindow))
	if !ok {
		return
	}
	report, err := s.Handoff(r.Context(), since, scopeFrom(r))
	if err != nil {
		s.queryFailed(w, "handoff", err)
		return
	}
	s.writeJSON(w, http.StatusOK, report)
}

// Handoff is what the endpoint answers, for the digest.
func (s *Server) Handoff(ctx context.Context, since time.Time, scope store.AggScope) (*query.HandoffReport, error) {
	now := time.Now().UTC()
	late, err := s.overdue(ctx, now, store.AggScope{Services: scope.Services, Owners: scope.Owners}) // it has no other filters
	if err != nil {
		return nil, err
	}
	return query.Handoff(ctx, s.store, s.tags.Load(), query.HandoffInput{
		Since: since, Now: now, Scope: scope, EnvOrder: s.configView.EnvOrder, Previews: s.previews, Migrations: s.migrations,
		Overdue: late.Items,
	})
}

// handleDORA reports change-failure rate and MTTR over a window (overall, per
// env, per owner). ?window= tunes the deploy→failure attribution span.
func (s *Server) handleDORA(w http.ResponseWriter, r *http.Request) {
	since, until, ok := s.statsWindow(w, r)
	if !ok {
		return
	}
	window, ok := s.windowParam(w, r, query.DefaultDORAWindow)
	if !ok {
		return
	}
	report, err := query.DORA(r.Context(), s.store, s.tags.Load(), since, until, window, scopeFrom(r), s.previews)
	if err != nil {
		s.queryFailed(w, "dora", err)
		return
	}
	s.writeJSON(w, http.StatusOK, report)
}

// handleChangesets lists the logical changes (grouped by app sha) active in a
// window — build → merge → per-env deploys collapsed into one row each.
func (s *Server) handleChangesets(w http.ResponseWriter, r *http.Request) {
	since, until, ok := s.statsWindow(w, r)
	if !ok {
		return
	}
	report, err := query.Changesets(r.Context(), s.store, s.tags.Load(), since, until, scopeFrom(r))
	if err != nil {
		s.queryFailed(w, "changesets", err)
		return
	}
	report.SortEnvs(s.configView.EnvOrder)
	s.writeJSON(w, http.StatusOK, report)
}

// handleEvent reports on one event: why it failed, and what a deploy brought.
func (s *Server) handleEvent(w http.ResponseWriter, r *http.Request) {
	ev, ok := s.eventByID(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	report, err := query.AboutEvent(r.Context(), s.store, s.tags.Load(), s.migrations, *ev)
	if err != nil {
		s.queryFailed(w, "event", err)
		return
	}
	s.writeJSON(w, http.StatusOK, report)
}

// AboutEvent is what the endpoint answers, for notifications.
func (s *Server) AboutEvent(ctx context.Context, id string) (*query.EventReport, error) {
	ev, err := s.store.EventByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return query.AboutEvent(ctx, s.store, s.tags.Load(), s.migrations, *ev)
}

// name says what the deploys among the events brought. On failure it writes the error
// response and returns false.
func (s *Server) name(w http.ResponseWriter, r *http.Request, events []model.Event) bool {
	if err := query.NameDeploys(r.Context(), s.store, s.tags.Load(), events); err != nil {
		s.queryFailed(w, "name deploys", err)
		return false
	}
	return true
}

// eventByID loads one event, answering 404 when there is none.
func (s *Server) eventByID(w http.ResponseWriter, r *http.Request, id string) (*model.Event, bool) {
	ev, err := s.store.EventByID(r.Context(), id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		s.writeError(w, http.StatusNotFound, "no event with id "+id)
		return nil, false
	case err != nil:
		s.queryFailed(w, "event by id", err)
		return nil, false
	}
	return ev, true
}

// resolveAnchor resolves the ?id=/?ts= anchor pair shared by /around and
// /blast: the anchor instant, plus the anchor event when id-anchored (nil for
// a bare ts). A resolved alert anchors where it began. On failure it writes the
// error response and returns ok=false.
func (s *Server) resolveAnchor(w http.ResponseWriter, r *http.Request) (anchor time.Time, ev *model.Event, ok bool) {
	q := r.URL.Query()
	switch {
	case q.Get("id") != "":
		ev, ok := s.eventByID(w, r, q.Get("id"))
		if !ok {
			return time.Time{}, nil, false
		}
		return ev.Began(), ev, true
	case q.Get("ts") != "":
		ts, ok := s.timeParam(w, r, "ts", time.Time{})
		return ts, nil, ok
	default:
		s.writeError(w, http.StatusBadRequest, "anchor needs ?ts= or ?id=")
		return time.Time{}, nil, false
	}
}

// handleAround returns the changes in a window BEFORE an instant — the
// "what changed right before this alert fired" question. Anchor by ts= or by
// an event id= (typically an alert's).
func (s *Server) handleAround(w http.ResponseWriter, r *http.Request) {
	anchor, _, ok := s.resolveAnchor(w, r)
	if !ok {
		return
	}
	window, ok := s.windowParam(w, r, defaultAroundWindow)
	if !ok {
		return
	}

	events, next, err := s.store.ListEvents(r.Context(), store.Filter{
		Since: anchor.Add(-window),
		Until: anchor,
	})
	if err != nil {
		s.queryFailed(w, "around", err)
		return
	}
	if !s.name(w, r, events) {
		return
	}
	s.writeJSON(w, http.StatusOK, EventsResponse{Events: events, NextCursor: next})
}

// handleBlast ranks the changes most likely to have caused an alert — or,
// anchored on a change, lists the alerts that fired after it. The
// score is a deterministic documented heuristic; see query.Blast.
func (s *Server) handleBlast(w http.ResponseWriter, r *http.Request) {
	anchorTS, anchorEv, ok := s.resolveAnchor(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	window, ok := s.windowParam(w, r, query.DefaultBlastWindow)
	if !ok {
		return
	}
	limit, ok := s.limitParam(w, r, 0) // zero: the query's default
	if !ok {
		return
	}
	report, err := query.Blast(r.Context(), s.store, query.BlastInput{
		Tags:    s.tags.Load(),
		Anchor:  anchorEv,
		TS:      anchorTS,
		Env:     q.Get("env"),
		Service: q.Get("service"),
		Window:  window,
		Limit:   limit,
	})
	if err != nil {
		s.queryFailed(w, "blast", err)
		return
	}
	s.writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleDoctor(w http.ResponseWriter, r *http.Request) {
	report, err := s.doctor(r.Context(), time.Now())
	if err != nil {
		s.queryFailed(w, "doctor", err)
		return
	}
	s.writeJSON(w, http.StatusOK, report)
}

func (s *Server) doctor(ctx context.Context, now time.Time) (*store.DoctorReport, error) {
	report, err := s.store.Doctor(ctx, now)
	if err != nil {
		return nil, err
	}
	// What never became rows is only known here, not to the store.
	report.WebhookMappingErrors = s.mapErrs.snapshot(now)
	report.Refused = s.refused.snapshot(now)
	report.Incomplete = s.incomplete.snapshot(now)
	for _, p := range s.polls.Health() {
		if !p.FailingSince.IsZero() {
			report.PollFailures = append(report.PollFailures, store.PollFailure{
				Source: p.Source, Since: p.FailingSince.UTC(), Repos: p.Repos, LastError: p.Error,
			})
		}
	}
	for _, name := range s.configView.Sources.Configured() {
		if !slices.ContainsFunc(report.Sources, func(h store.SourceHealth) bool { return h.Source == name }) {
			report.Waiting = append(report.Waiting, name)
		}
	}
	if report.WaitingClusters, err = s.waitingClusters(ctx, report.Sources); err != nil {
		return nil, err
	}
	if report.Unheard, err = s.unheard(ctx, now); err != nil {
		return nil, err
	}
	if report.Conflicts, err = s.store.Conflicts(ctx, now.Add(-unheardWindow)); err != nil {
		return nil, err
	}
	report.Aliases, err = query.Aliases(ctx, s.store, s.tags.Load(), s.previews)
	return report, err
}

// waitingClusters lists the clusters that rules name and nothing has come from, for
// sources that work otherwise.
func (s *Server) waitingClusters(ctx context.Context, active []store.SourceHealth) ([]string, error) {
	var named []string
	for _, rule := range s.snapshotConfig().Rules {
		m := rule.Match
		works := slices.ContainsFunc(active, func(h store.SourceHealth) bool { return h.Source == m.Source })
		if works && m.Cluster != "" && !strings.ContainsAny(m.Cluster, "*?[") && rule.Set.Cluster == "" {
			named = append(named, m.Cluster)
		}
	}
	if len(named) == 0 {
		return nil, nil
	}
	seen, err := s.store.Clusters(ctx)
	if err != nil {
		return nil, err
	}
	slices.Sort(named)
	return slices.DeleteFunc(slices.Compact(named), func(name string) bool { return slices.Contains(seen, name) }), nil
}

// EventsResponse is the paginated /api/events reply.
type EventsResponse struct {
	Events     []model.Event `json:"events"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	f, ok := s.eventFilter(w, r)
	if !ok {
		return
	}
	if f.Limit, ok = s.limitParam(w, r, 0); !ok { // zero: the store's default
		return
	}
	f.Cursor = r.URL.Query().Get("cursor")

	events, next, err := s.store.ListEvents(r.Context(), f)
	if errors.Is(err, store.ErrInvalidCursor) {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		s.queryFailed(w, "list events", err)
		return
	}
	if !s.name(w, r, events) {
		return
	}
	s.writeJSON(w, http.StatusOK, EventsResponse{Events: events, NextCursor: next})
}
