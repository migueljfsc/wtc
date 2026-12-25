package server

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/metrics"
)

// access is what a bearer token allows.
type access int

const (
	noAccess   access = iota
	readAccess        // look at everything
	fullAccess        // also change rules, post events and download a backup
)

// requireAccess enforces static bearer-token auth. A token that is valid but may
// not do this gets 403, never 401: the portal signs out on a 401.
func (s *Server) requireAccess(need access, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deny := s.writeError
		if source, ok := strings.CutPrefix(r.URL.Path, "/ingest/"); ok {
			deny = func(w http.ResponseWriter, code int, msg string) { s.refuse(w, source, code, msg) }
		}
		token := bearerToken(r)
		if token == "" {
			deny(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		switch got := s.tokenAccess(token); {
		case got == noAccess:
			deny(w, http.StatusUnauthorized, "invalid bearer token")
		case got < need:
			deny(w, http.StatusForbidden, "this token is read-only")
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func bearerToken(r *http.Request) string {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return token
}

// tokenAccess looks a token up in the configured lists. Empty lists deny
// everything; a token in both has full access.
func (s *Server) tokenAccess(token string) access {
	isToken := func(want string) bool { return sameSecret(want, token) }
	switch {
	case slices.ContainsFunc(s.tokens, isToken):
		return fullAccess
	case slices.ContainsFunc(s.readTokens, isToken):
		return readAccess
	default:
		return noAccess
	}
}

// withSecurityHeaders keeps browsers from framing the embedded UI, guessing
// content types, and passing on a feed URL with its token.
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// withCORS emits cross-origin headers for the portal SPA and answers
// preflight OPTIONS requests. Off (no headers) when no origins are configured;
// a lone "*" allows any origin. The Origin is always echoed (never a literal
// "*") with Vary: Origin, so responses stay correct behind shared caches and a
// future credentialed mode keeps working.
func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && s.originAllowed(origin) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// originAllowed reports whether origin is permitted by the configured
// allow-list. A single "*" entry permits any origin.
func (s *Server) originAllowed(origin string) bool {
	for _, o := range s.corsOrigins {
		if o == "*" || o == origin {
			return true
		}
	}
	return false
}

// statusRecorder captures the response code for request logging.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Flush forwards to the underlying writer so SSE handlers (which type-assert
// http.Flusher) work through the logging wrapper.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(rec, r)
		elapsed := time.Since(start)
		// The metric's path label is the matched ROUTE PATTERN (the mux sets
		// r.Pattern during ServeHTTP), never the raw URL — raw paths carry
		// shas/ULIDs and would explode cardinality. Unrouted requests (404s,
		// CORS preflights answered before the mux) share one bucket.
		pattern := r.Pattern
		if _, p, ok := strings.Cut(pattern, " "); ok {
			pattern = p // strip the method prefix; it is its own label
		}
		if pattern == "" {
			pattern = "unmatched"
		}
		metrics.HTTPDuration.
			WithLabelValues(pattern, r.Method, strconv.Itoa(rec.status)).
			Observe(elapsed.Seconds())
		s.log.Info("http",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", elapsed.Milliseconds(),
		)
	})
}
