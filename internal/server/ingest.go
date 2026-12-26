package server

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"net/http"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/flux"
	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// What the ingest handlers have in common: authenticate, read, infer, store,
// answer.

const maxBodyBytes = 1 << 20 // 1 MiB

// wtcTokenHeader carries the shared secret of senders that can't sign a body.
const wtcTokenHeader = "X-WTC-Token" //nolint:gosec // a header name, not a credential

// IngestResponse is the reply of endpoints that take one event.
type IngestResponse struct {
	ID      string `json:"id"`
	Deduped bool   `json:"deduped"`
}

// ingestCounts is the reply of endpoints whose deliveries can carry several
// events: a push has many commits.
type ingestCounts struct {
	Ingested int `json:"ingested"`
	Deduped  int `json:"deduped"`
}

// status is 202 when the delivery carried nothing we model (a ping, a closed
// PR), 201 when at least one row is new, and 200 when all of them were known.
func (c ingestCounts) status() int {
	switch {
	case c.Ingested > c.Deduped:
		return http.StatusCreated
	case c.Ingested > 0:
		return http.StatusOK
	default:
		return http.StatusAccepted
	}
}

// readBody reads a bounded request body, answering 413 when it can't.
func (s *Server) readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		s.writeError(w, http.StatusRequestEntityTooLarge, "body too large or unreadable")
		return nil, false
	}
	return body, true
}

// applyRules infers env, service and the like. Rules failing must not drop the
// event; it lands unenriched.
func (s *Server) applyRules(ef normalize.EventFacts) {
	if err := s.engine.Apply(ef.Event, ef.Facts); err != nil {
		s.log.Error("rules apply", "dedup_key", ef.Event.DedupKey, "error", err)
	}
}

// storeEvent stores one event, answering the request when that fails.
func (s *Server) storeEvent(w http.ResponseWriter, r *http.Request, source string, ev *model.Event) (id string, deduped, ok bool) {
	id, deduped, err := s.store.Ingest(r.Context(), ev)
	switch {
	case err == nil:
		return id, deduped, true
	case errors.Is(err, r.Context().Err()):
		// The client went away; nobody to answer.
	case errors.Is(err, store.ErrStoreClosed):
		s.writeError(w, http.StatusServiceUnavailable, "server is shutting down")
	default:
		s.log.Error("ingest", "source", source, "error", err)
		s.writeError(w, http.StatusInternalServerError, "storage error")
	}
	return "", false, false
}

// writeStored answers with the row one event ended up in.
func (s *Server) writeStored(w http.ResponseWriter, id string, deduped bool) {
	code := http.StatusCreated
	if deduped {
		code = http.StatusOK
	}
	s.writeJSON(w, code, IngestResponse{ID: id, Deduped: deduped})
}

// ingestAll runs a delivery's events through the rules and stores them,
// answering the request when storage fails.
func (s *Server) ingestAll(w http.ResponseWriter, r *http.Request, source string, efs []normalize.EventFacts) (ingestCounts, bool) {
	var n ingestCounts
	for _, ef := range efs {
		s.applyRules(ef)
		_, deduped, ok := s.storeEvent(w, r, source, ef.Event)
		if !ok {
			return n, false
		}
		n.Ingested++
		if deduped {
			n.Deduped++
		}
	}
	return n, true
}

// ingestReconcile is the rest of the pipeline for GitOps engines, which report
// every reconcile of every object: drop what is out of scope and what repeats,
// store the rest.
func (s *Server) ingestReconcile(w http.ResponseWriter, r *http.Request, source string, ef normalize.EventFacts, scope *normalize.CompiledScope, sup *flux.Suppressor, repeats flux.Repeats) {
	// Scope matches raw facts only, so the decision is independent of
	// inference and third-party controllers never enter the ledger.
	if !scope.Permit(ef.Facts) {
		metrics.Filtered.WithLabelValues(source).Inc()
		s.writeStatus(w, "filtered")
		return
	}
	s.applyRules(ef)
	s.heard.from(ef.Event) // dropped repeats are a sign of life, too

	// Repeats inside the window are shed before the ledger is asked.
	key := cmp.Or(repeats.Object, repeats.State, ef.Event.DedupKey)
	if sup.Suppress(key, repeats.State+repeats.Gone, time.Now()) {
		metrics.Suppressed.WithLabelValues(source).Inc()
		s.writeStatus(w, "suppressed")
		return
	}
	if repeats.Object != "" {
		// Two deliveries about one object must not both find the ledger unaware.
		s.reconciling.Lock()
		defer s.reconciling.Unlock()
		id, last, err := s.store.LatestKey(r.Context(), repeats.Object, ef.Event.TS)
		if err != nil {
			sup.Forget(key)
			s.log.Error("ingest", "source", source, "error", err)
			s.writeError(w, http.StatusInternalServerError, "storage error")
			return
		}
		if repeats.Of(last) {
			// Entries from before wtc or Flux knew the commit get it now.
			if err := s.store.SetManifestsCommit(r.Context(), id, ef.Event.Ref); err != nil {
				s.log.Error("ingest", "source", source, "error", err)
			}
			s.writeStored(w, id, true)
			return
		}
	}
	id, deduped, ok := s.storeEvent(w, r, source, ef.Event)
	if !ok {
		sup.Forget(key) // not stored: let the sender's retry through
		return
	}
	s.log.Info("reconcile", "source", source, "object", ef.Event.Title, "deduped", deduped)
	s.writeStored(w, id, deduped)
}

// writeStatus acknowledges a delivery that was deliberately not stored.
func (s *Server) writeStatus(w http.ResponseWriter, status string) {
	s.writeJSON(w, http.StatusAccepted, map[string]string{"status": status})
}

// sameSecret compares a shared secret in constant time. Without a secret nothing
// matches.
func sameSecret(want, got string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

// validHexHMAC computes HMAC-<algo> over body and constant-time compares it to
// the hex signature got. Empty got fails. Hex encoding covers our target
// senders (github/flux/tfc/harbor); base64 senders are out of scope for v1.
func validHexHMAC(algo, secret, got string, body []byte) bool {
	var h func() hash.Hash
	switch algo {
	case "", "sha256":
		h = sha256.New
	case "sha512":
		h = sha512.New
	case "sha1":
		h = sha1.New
	default:
		return false
	}
	sig, err := hex.DecodeString(got)
	if err != nil || len(sig) == 0 {
		return false
	}
	mac := hmac.New(h, []byte(secret))
	mac.Write(body)
	return hmac.Equal(sig, mac.Sum(nil))
}
