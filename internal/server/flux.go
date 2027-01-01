package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/flux"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// handleIngestFlux verifies the notification-controller generic-hmac
// signature (X-Signature: sha256=<hex>, pinned by captured deliveries) and
// runs the full pipeline: parse → normalize → rules → suppress → ingest.
func (s *Server) handleIngestFlux(w http.ResponseWriter, r *http.Request) {
	if s.fluxHMACKey == "" {
		s.refuse(w, "flux", http.StatusServiceUnavailable, "flux ingest not configured (sources.flux.hmac_key)")
		return
	}

	body, ok := s.readBody(w, r)
	if !ok {
		return
	}

	// The generic-hmac provider signs the raw body; accept the hex signature with
	// or without its "sha256=" prefix.
	sig := strings.TrimPrefix(r.Header.Get("X-Signature"), "sha256=")
	if !validHexHMAC("sha256", s.fluxHMACKey, sig, body) {
		// Capture even rejected deliveries (marked) so a mistaken assumption
		// about the header format is visible in the capture dir instead of
		// silently dropping everything. Auth still fails closed.
		s.capture(r, "flux", "unverified", body, "X-Signature", "Gotk-Component")
		s.refuse(w, "flux", http.StatusUnauthorized, "invalid flux signature: the sender's key is not the one in sources.flux.hmac_key")
		return
	}
	s.capture(r, "flux", "event", body, "X-Signature", "Gotk-Component")

	fe, err := flux.Parse(body)
	if err != nil {
		s.refuse(w, "flux", http.StatusBadRequest, err.Error())
		return
	}
	fe.Tags = s.tags.Load()
	// Two deliveries about one object must not both find the ledger unaware.
	s.reconciling.Lock()
	defer s.reconciling.Unlock()
	if err := s.noteApplied(r.Context(), flux.AppliedBy(fe)); err != nil {
		s.fluxFailed(w, err)
		return
	}
	before, err := s.noteSchedule(r.Context(), flux.ScheduleOf(fe), time.Now())
	if err != nil {
		s.fluxFailed(w, err)
		return
	}
	ev, facts, report := flux.Normalize(fe, time.Now())
	if ev == nil {
		// Nothing happened, or not yet: the outcome is an event of its own.
		s.writeStatus(w, "ignored")
		return
	}
	ef := normalize.EventFacts{Event: ev, Facts: facts}
	if !s.permitted(w, "flux", s.fluxScope, ef) {
		return
	}
	if err := s.noteBlocked(r.Context(), ef, report); err != nil {
		s.fluxFailed(w, err)
		return
	}
	if report.Blocked != nil {
		s.writeStatus(w, "ignored")
		return
	}
	key := report.Object
	if report.Counted(ev) {
		key = ev.DedupKey                      // two of them are no repeat, however alike
		s.fluxSuppressor.Forget(report.Object) // whatever else it says after that is news
	}
	if len(report.Changes) > 0 {
		s.fluxSuppressor.Forget(key) // whatever comes of it is news
	} else if s.shed(w, "flux", s.fluxSuppressor, key, report.Same+report.Gone+ev.Title) {
		return
	}

	report.Heard = before.Heard
	if !s.followed[report.Object] {
		report.Away = s.started
	} else if before.Silent(time.Now()) {
		report.Away = before.Heard
	}
	settle := s.settle
	if report.Action != "" {
		settle = s.settleAction
	}
	known, err := settle(r.Context(), ev, facts, report)
	if !strings.HasPrefix(ev.DedupKey, report.Same) {
		s.fluxSuppressor.Forget(key) // it closed the entry of another commit, and will be back about its own
	}
	switch {
	case errors.Is(err, errNoNews):
		s.followed[report.Object] = true
		s.writeStatus(w, "ignored")
		return
	case err != nil:
		s.fluxFailed(w, err)
	case known != "":
		s.followed[report.Object] = true
		s.writeStored(w, known, true)
		return
	case s.storeReconcile(w, r, "flux", ef):
		s.followed[report.Object] = true
		return
	}
	s.fluxSuppressor.Forget(key) // not stored: let the sender's retry through
}

// errNoNews is what settle returns for an event that isn't stored, although no entry says so.
var errNoNews = errors.New("no news")

// settle finds out what an event adds to the ledger. It returns the id of the entry
// that says it all already, or "" when the event is to be stored.
func (s *Server) settle(ctx context.Context, ev *model.Event, facts normalize.Facts, report flux.Report) (known string, err error) {
	if facts.ObjectKind == "HelmRelease" && ev.Kind != model.KindManual && ev.Ref == "" {
		if err := s.nameCommit(ctx, ev, facts, nil); err != nil {
			return "", err
		}
	}
	last, err := s.store.LatestByKey(ctx, report.Object, ev.TS)
	if err != nil {
		return "", err
	}
	if !report.Began.IsZero() && last != nil {
		if report.NoteLost(last) {
			if err := s.store.Amend(ctx, last); err != nil {
				return "", err
			}
		}
		if last, err = s.catchUp(ctx, report, last, ev.TS); err != nil {
			return "", err
		}
	}
	if len(report.Changes) > 0 {
		entry, err := s.store.FirstByKey(ctx, report.Same, ev.TS) // its outcome was faster, or this is sent again
		if err != nil {
			return "", err
		}
		if entry == nil && report.Continues(last) {
			entry = last
		}
		if entry != nil {
			if !report.Amend(entry) {
				return entry.ID, nil
			}
			if entry.Kind, err = s.reconcileKind(ctx, report, *entry); err != nil {
				return "", err
			}
			return entry.ID, s.store.Amend(ctx, entry)
		}
	}
	if report.Restores() {
		if report.Replaced, err = s.replaced(ctx, report, ev.TS); err != nil {
			return "", err
		}
	}
	if report.Undoes(last) {
		last.Title, last.Payload = ev.Title, ev.Payload
		return last.ID, s.store.Amend(ctx, last)
	}
	if !report.Settle(ev, last) {
		if report.FailsAgain(ev, last) {
			flux.AddAttempt(last, ev)
			return last.ID, s.store.Amend(ctx, last)
		}
		if last == nil {
			return "", errNoNews
		}
		return last.ID, nil
	}
	if report.NoteMissed(ev, last) {
		s.fluxSuppressor.Forget(report.Object) // the next one shows what it was
	}
	if ev.Kind, err = s.reconcileKind(ctx, report, *ev); err != nil {
		return "", err
	}
	if last != nil && last.DedupKey == ev.DedupKey && last.Kind != ev.Kind {
		last.Kind = ev.Kind
		return "", s.store.Amend(ctx, last)
	}
	return "", nil
}

// replaced finds what an object deployed last, if somebody deployed something else in its
// place since then and the report says that Flux undid that.
func (s *Server) replaced(ctx context.Context, report flux.Report, at time.Time) (*model.Event, error) {
	own, err := s.store.LatestDeployByKey(ctx, report.Object, at)
	if err != nil || own == nil || own.Env == "" || own.Service == "" {
		return nil, err
	}
	others, _, err := s.store.ListEvents(ctx, store.Filter{
		Kinds: []string{string(model.KindDeploy), string(model.KindRollback)}, Statuses: []string{string(model.StatusSucceeded)},
		Envs: []string{own.Env}, Services: []string{own.Service}, Since: own.TS, Until: at, Limit: recentEntries,
	})
	if err != nil {
		return nil, err
	}
	did, wait := report.Undid(slices.DeleteFunc(others, func(e model.Event) bool { return e.Source == own.Source || !store.Follows(e, *own) }))
	if wait {
		s.fluxSuppressor.Forget(report.Object)
	}
	if !did {
		return nil, nil
	}
	return own, nil
}

// recentEntries are more than there can be about a release between two attempts.
const recentEntries = 20

// settleAction is settle for an install, an upgrade or another action of Helm. Flux
// repeats these until they work.
func (s *Server) settleAction(ctx context.Context, ev *model.Event, facts normalize.Facts, report flux.Report) (known string, err error) {
	entries, err := s.store.RecentByKey(ctx, report.Object, ev.TS, recentEntries)
	if err != nil {
		return "", err
	}
	if e := report.Known(ev, entries); e != nil {
		return e.ID, nil
	}
	if ev.Ref == "" {
		if err := s.nameCommit(ctx, ev, facts, flux.Failing(entries)); err != nil {
			return "", err
		}
	}
	e := report.Repeats(ev, entries)
	if e == nil {
		return "", nil
	}
	flux.AddAttempt(e, ev)
	return e.ID, s.store.Amend(ctx, e)
}

// reconcileKind tells a Kustomization that changed something itself from one that only
// passed a commit on to HelmReleases or other Kustomizations. These report what comes
// of it, so that isn't another deploy, unless it repairs the Kustomization.
func (s *Server) reconcileKind(ctx context.Context, report flux.Report, e model.Event) (model.Kind, error) {
	changes := flux.ChangesOf(e)
	if len(changes) == 0 || e.Kind == model.KindManual {
		return e.Kind, nil
	}
	if e.Status != model.StatusFailed {
		entries, err := s.store.RecentByKey(ctx, report.Object, e.TS, recentEntries)
		if err != nil {
			return "", err
		}
		if kind := flux.Repairs(e, entries); kind.Deploys() {
			return kind, nil
		}
	}
	if flux.OnlySetup(changes) {
		return model.KindConfigChange, nil
	}
	carried := flux.Carried(changes)
	blamed := false
	for _, c := range carried {
		inNamespace := strings.TrimSuffix(flux.Key(e.Cluster, c.Kind, c.Namespace, ""), ":")
		if any, err := s.store.LatestByKey(ctx, inNamespace, time.Now()); err != nil {
			return "", err
		} else if any == nil {
			return model.KindDeploy, nil // the Alert leaves them out
		}
		entries, err := s.store.RecentByKey(ctx, flux.Key(e.Cluster, c.Kind, c.Namespace, c.Name), e.TS, recentEntries)
		if err != nil {
			return "", err
		}
		blamed = blamed || len(entries) > 0 && entries[0].Status == model.StatusFailed || flux.Failing(entries) != nil
	}
	if len(carried) == 0 || e.Status == model.StatusFailed && !blamed {
		return model.KindDeploy, nil
	}
	return model.KindReconcile, nil
}

func (s *Server) fluxFailed(w http.ResponseWriter, err error) {
	s.log.Error("ingest", "source", "flux", "error", err)
	s.writeError(w, http.StatusInternalServerError, "storage error")
}

// noteSchedule remembers that a Kustomization reported, and when it will again. Every message
// counts, also those that are no news. It returns what was known before.
func (s *Server) noteSchedule(ctx context.Context, k *flux.Schedule, now time.Time) (before model.Reconciler, err error) {
	if k == nil {
		return before, nil
	}
	gone := k.Deleted
	if k.Ended {
		gone = append(gone, k.Object)
	}
	for _, object := range gone {
		if err := s.store.ForgetReconciler(ctx, k.Cluster, object); err != nil {
			return before, err
		}
	}
	if k.Ended {
		return before, nil
	}
	if k.Gone != "" {
		if e, err := s.store.LatestByKey(ctx, k.Gone, now); err != nil || e != nil {
			return before, err // it is deleted, and this is its last word
		}
	}
	return s.store.NoteReconciler(ctx, k.Cluster, k.Object, k.Every, now)
}

// noteBlocked remembers that an object waits for another, or that it goes on. Any other word
// about it means the latter, also one that is no news. What waited for a HelmRelease that works
// now goes on, too, and says nothing if it has nothing to change.
func (s *Server) noteBlocked(ctx context.Context, ef normalize.EventFacts, report flux.Report) error {
	if report.Frees != "" {
		if err := s.store.UnblockReason(ctx, ef.Event.Cluster, report.Frees); err != nil {
			return err
		}
	}
	if report.Blocked == nil {
		return s.store.Unblock(ctx, ef.Event.Cluster, ef.Facts.ObjectKind+"/"+ef.Facts.Namespace+"/"+ef.Facts.ObjectName)
	}
	b := *report.Blocked
	return s.engine.Use(func(rules *normalize.Engine) error {
		if err := rules.Apply(ef.Event, ef.Facts); err != nil {
			s.log.Error("rules apply", "object", b.Object, "error", err)
		}
		b.Env, b.Service, b.Owner, b.Heard = ef.Event.Env, ef.Event.Service, ef.Event.Owner, time.Now()
		return s.store.NoteBlocked(ctx, b)
	})
}

// noteApplied remembers which commit a Kustomization's HelmReleases are at. It counts
// even when the Kustomization itself is out of scope.
func (s *Server) noteApplied(ctx context.Context, a *flux.Applied) error {
	if a == nil {
		return nil
	}
	for _, o := range a.Deleted {
		if err := s.store.DeleteRelease(ctx, a.Cluster, o.Namespace, o.Name); err != nil {
			return err
		}
	}
	releases, err := s.store.ReleasesOf(ctx, a.Cluster, a.Kustomization)
	if err != nil {
		return err
	}
	for _, o := range a.Releases {
		if slices.ContainsFunc(releases, func(r model.Release) bool { return r.Namespace == o.Namespace && r.Name == o.Name }) {
			continue
		}
		r, err := s.store.Release(ctx, a.Cluster, o.Namespace, o.Name)
		if err != nil {
			return err
		}
		releases = append(releases, r)
	}
	for _, r := range releases {
		before := r
		r.Kustomization = a.Kustomization
		if early := a.Note(&r); early != "" {
			err = s.store.SetRef(ctx, early, a.Ref)
		} else if !r.AppliedAt.Equal(before.AppliedAt) {
			err = s.noteOvertaken(ctx, a, &r)
		}
		if err != nil {
			return err
		}
		if r != before {
			if err := s.store.SaveRelease(ctx, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// noteOvertaken gives a failure its own entry that was taken for a retry, because the
// commit it is about hadn't been reported yet.
func (s *Server) noteOvertaken(ctx context.Context, a *flux.Applied, r *model.Release) error {
	entries, err := s.store.RecentByKey(ctx, flux.Key(r.Cluster, "HelmRelease", r.Namespace, r.Name), a.At, recentEntries)
	if err != nil {
		return err
	}
	entry, next := a.Overtook(r, entries, time.Now())
	if entry == nil {
		return nil
	}
	if err := s.store.Amend(ctx, entry); err != nil {
		return err
	}
	_, _, err = s.store.Ingest(ctx, next)
	return err
}

// nameCommit adds the commit to a HelmRelease's event, unless it is a second delivery.
func (s *Server) nameCommit(ctx context.Context, ev *model.Event, facts normalize.Facts, failing *model.Event) error {
	if known, err := s.store.HasKey(ctx, ev.DedupKey); err != nil || known {
		return err
	}
	r, err := s.store.Release(ctx, facts.Cluster, facts.Namespace, facts.ObjectName)
	if err != nil {
		return err
	}
	before := r
	if err := flux.NameCommit(&r, ev, facts.Reason, failing); err != nil || r == before {
		return err
	}
	return s.store.SaveRelease(ctx, r)
}
