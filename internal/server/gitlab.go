package server

import (
	"cmp"
	"net/http"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/gitlab"
)

// handleIngestGitLab verifies the static X-Gitlab-Token shared secret, captures
// the raw delivery, and runs the full pipeline: parse → normalize → rules →
// ingest. GitLab does not HMAC-sign webhook bodies (it sends the secret
// verbatim in X-Gitlab-Token), so auth is a constant-time compare of that
// header — the same shape as /ingest/argocd. The poller (outbound API) is the
// primary path for private deployments; this endpoint is the peer webhook mode
// and converges on the same Events + dedup keys, so both can run at once.
func (s *Server) handleIngestGitLab(w http.ResponseWriter, r *http.Request) {
	if s.gitlabWebhookToken == "" {
		// Fail closed: without a shared secret we cannot authenticate GitLab.
		s.writeError(w, http.StatusServiceUnavailable, "gitlab webhooks not configured (sources.gitlab.webhook_secret)")
		return
	}

	body, ok := s.readBody(w, r)
	if !ok {
		return
	}

	if !sameSecret(s.gitlabWebhookToken, r.Header.Get("X-Gitlab-Token")) {
		s.writeError(w, http.StatusUnauthorized, "invalid gitlab webhook token")
		return
	}

	event := r.Header.Get("X-Gitlab-Event")
	s.capture(r, "gitlab", cmp.Or(event, "gitlab"), body, "X-Gitlab-Event", "X-Gitlab-Instance")

	efs, err := gitlab.ParseWebhook(body, time.Now())
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	n, ok := s.ingestAll(w, r, "gitlab", efs)
	if !ok {
		return
	}
	s.log.Info("gitlab delivery", "event", event, "ingested", n.Ingested, "deduped", n.Deduped)
	s.writeJSON(w, n.status(), n)
}
