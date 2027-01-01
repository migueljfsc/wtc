package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/github"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// deployed leaves out the deployments that are no deploys: those to an environment that no
// rule names, and those that ended before they began.
func (s *Server) deployed(ctx context.Context, efs []normalize.EventFacts) ([]normalize.EventFacts, error) {
	var out []normalize.EventFacts
	for _, ef := range efs {
		if !s.engine.Load().Deploys(ef.Facts) {
			continue
		}
		if github.MayNotHaveBegun(ef.Facts) {
			began, err := s.store.HasKey(ctx, ef.Event.DedupKey)
			if err != nil {
				return nil, err
			}
			if !began {
				continue
			}
		}
		out = append(out, ef)
	}
	return out, nil
}

// handleIngestGitHub verifies X-Hub-Signature-256, captures the raw delivery,
// then parses the event envelope and runs the full pipeline: normalize → rules
// → ingest. Webhook and poller converge on the same Events + dedup keys,
// so both modes can run simultaneously — the webhook gives latency, the poller
// remains the idempotent loss-recovery sweeper.
func (s *Server) handleIngestGitHub(w http.ResponseWriter, r *http.Request) {
	if s.webhookSecret == "" {
		// Fail closed: without a shared secret we cannot authenticate GitHub.
		s.refuse(w, "github", http.StatusServiceUnavailable, "github webhooks not configured (sources.github.webhook_secret)")
		return
	}

	body, ok := s.readBody(w, r)
	if !ok {
		return
	}

	sig, ok := strings.CutPrefix(r.Header.Get("X-Hub-Signature-256"), "sha256=")
	if !ok || !validHexHMAC("sha256", s.webhookSecret, sig, body) {
		s.refuse(w, "github", http.StatusUnauthorized, "invalid webhook signature: the sender's secret is not the one in sources.github.webhook_secret")
		return
	}

	event := r.Header.Get("X-GitHub-Event")
	delivery := r.Header.Get("X-GitHub-Delivery")
	s.capture(r, "github", event+"-"+delivery, body, "X-GitHub-Event", "X-GitHub-Delivery", "X-GitHub-Hook-ID")

	efs, err := github.ParseWebhook(event, body, time.Now())
	if err != nil {
		s.refuse(w, "github", http.StatusBadRequest, err.Error())
		return
	}

	if event == "deployment_status" {
		if efs, err = s.deployed(r.Context(), efs); err != nil {
			s.log.Error("ingest", "source", "github", "error", err)
			s.writeError(w, http.StatusInternalServerError, "storage error")
			return
		}
	}
	tag, tagged := github.PushedTag(event, body)
	s.saveTag(r.Context(), tag, tagged)
	n, ok := s.ingestAll(w, r, "github", efs)
	if !ok {
		return
	}
	s.log.Info("github delivery", "event", event, "delivery", delivery, "ingested", n.Ingested, "deduped", n.Deduped)
	s.writeJSON(w, n.status(), n)
}
