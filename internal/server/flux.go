package server

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/flux"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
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
	if err := s.noteApplied(r.Context(), flux.AppliedBy(fe)); err != nil {
		s.fluxFailed(w, err)
		return
	}
	ev, facts, repeats := flux.Normalize(fe, time.Now())
	if ev == nil {
		// Nothing happened, or not yet: the outcome is an event of its own.
		s.writeStatus(w, "ignored")
		return
	}
	if facts.ObjectKind == "HelmRelease" && s.fluxScope.Permit(facts) {
		if err := s.nameCommit(r.Context(), ev, facts); err != nil {
			s.fluxFailed(w, err)
			return
		}
	}
	s.ingestReconcile(w, r, "flux", normalize.EventFacts{Event: ev, Facts: facts}, s.fluxScope, s.fluxSuppressor, repeats)
}

func (s *Server) fluxFailed(w http.ResponseWriter, err error) {
	s.log.Error("ingest", "source", "flux", "error", err)
	s.writeError(w, http.StatusInternalServerError, "storage error")
}

// noteApplied remembers which commit a Kustomization's HelmReleases are at. It counts
// even when the Kustomization itself is out of scope.
func (s *Server) noteApplied(ctx context.Context, a *flux.Applied) error {
	if a == nil {
		return nil
	}
	s.releases.Lock()
	defer s.releases.Unlock()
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
			if err := s.store.SetRef(ctx, early, a.Ref); err != nil {
				return err
			}
		}
		if r != before {
			if err := s.store.SaveRelease(ctx, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// nameCommit adds the commit to a HelmRelease's event, unless it is a second delivery.
func (s *Server) nameCommit(ctx context.Context, ev *model.Event, facts normalize.Facts) error {
	s.releases.Lock()
	defer s.releases.Unlock()
	if known, err := s.store.HasKey(ctx, ev.DedupKey); err != nil || known {
		return err
	}
	r, err := s.store.Release(ctx, facts.Cluster, facts.Namespace, facts.ObjectName)
	if err != nil {
		return err
	}
	before := r
	flux.NameCommit(&r, ev, facts.Reason)
	if r == before {
		return nil
	}
	return s.store.SaveRelease(ctx, r)
}
