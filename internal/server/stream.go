package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/migueljfsc/wtc/internal/metrics"
)

// streamPing is how often an idle stream sends a comment, which keeps proxies
// from closing it.
const streamPing = 25 * time.Second

// CloseStreams ends every live stream. They never finish by themselves, so a
// graceful shutdown would otherwise wait for them until it times out. Pass it to
// http.Server.RegisterOnShutdown.
func (s *Server) CloseStreams() { s.closeOnce.Do(func() { close(s.closing) }) }

// handleStream is the SSE live feed: every new event, and every event whose
// status changes, is pushed as a `data: <event json>` frame. Bearer-authed (via the route table); the portal
// consumes it with fetch (EventSource can't set the Authorization header).
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // stop nginx/proxies buffering the stream

	sub := s.store.Subscribe()
	defer s.store.Unsubscribe(sub)

	metrics.SSEConnections.Inc()
	defer metrics.SSEConnections.Dec()

	// Open the stream immediately so the client's fetch resolves.
	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	ping := time.NewTicker(streamPing)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.closing:
			return
		case ev, open := <-sub:
			if !open {
				return
			}
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
