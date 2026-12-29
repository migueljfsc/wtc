package server

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// Atom feed (pull-based awareness): a read-only subscription surface for
// feed readers, no sink or webhook required. Registered at /feed (not under
// /api — it serves XML and is not part of the JSON contract). Feed readers
// cannot set headers, so the token may arrive as ?token= instead of the
// Authorization header; both are constant-time compared. The token lands in
// reader config/history, which is what read_tokens are for.

const (
	feedDefaultLimit = 50
	feedMaxLimit     = 200
)

type atomFeed struct {
	XMLName xml.Name    `xml:"feed"`
	NS      string      `xml:"xmlns,attr"`
	Title   string      `xml:"title"`
	ID      string      `xml:"id"`
	Updated string      `xml:"updated"`
	Author  atomAuthor  `xml:"author"`
	Entries []atomEntry `xml:"entry"`
}

type atomAuthor struct {
	Name string `xml:"name"`
}

type atomEntry struct {
	Title   string    `xml:"title"`
	ID      string    `xml:"id"`
	Updated string    `xml:"updated"`
	Link    *atomLink `xml:"link,omitempty"`
	Content string    `xml:"content"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
}

// feedAuthorized accepts any token from the Authorization header or the
// ?token= query parameter. Same fail-closed semantics as requireAccess.
func (s *Server) feedAuthorized(r *http.Request) bool {
	token := bearerToken(r)
	if token == "" {
		token = r.URL.Query().Get("token")
	}
	return s.tokenAccess(token) >= readAccess
}

// handleFeed serves recent events as Atom. Filters mirror the /events facet
// params, plus limit.
func (s *Server) handleFeed(w http.ResponseWriter, r *http.Request) {
	if !s.feedAuthorized(r) {
		s.writeError(w, http.StatusUnauthorized, "missing or invalid token (Authorization header or ?token=)")
		return
	}

	f, ok := s.eventFilter(w, r)
	if !ok {
		return
	}
	limit, ok := s.limitParam(w, r, feedDefaultLimit)
	if !ok {
		return
	}
	f.Limit = min(limit, feedMaxLimit)

	events, _, err := s.store.ListEvents(r.Context(), f)
	if err != nil {
		s.queryFailed(w, "feed: list events", err)
		return
	}
	if !s.name(w, r, events) {
		return
	}

	updated := time.Now().UTC()
	if len(events) > 0 {
		updated = events[0].TS // newest first
	}
	feed := atomFeed{
		NS:      "http://www.w3.org/2005/Atom",
		Title:   "wtc changes",
		ID:      "urn:wtc:feed",
		Updated: updated.Format(time.RFC3339),
		Author:  atomAuthor{Name: "wtc"},
		Entries: make([]atomEntry, 0, len(events)),
	}
	for _, ev := range events {
		feed.Entries = append(feed.Entries, feedEntry(ev))
	}

	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	_, _ = w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(feed); err != nil {
		s.log.Error("feed: encode", "error", err)
	}
}

func feedEntry(ev model.Event) atomEntry {
	env := model.Names(ev.Envs())
	if env == "" {
		env = "unmapped"
	}
	subject := model.Names(ev.Services())
	if subject == "" {
		subject = ev.Repo
	}
	title := fmt.Sprintf("[%s] %s", env, ev.Kind)
	if subject != "" {
		title += " " + subject
	}
	title += fmt.Sprintf(" %s — %s", ev.Status, ev.Headline())

	e := atomEntry{
		Title: title,
		// Feed readers dedupe on entry id, and a status transition updates the
		// row in place (same ULID) — so the id carries the status, mirroring
		// the (event id, status) notification idempotency key. A transition
		// then appears as a new entry instead of being swallowed.
		ID:      fmt.Sprintf("urn:wtc:%s:%s", ev.ID, ev.Status),
		Updated: ev.TS.Format(time.RFC3339),
		Content: fmt.Sprintf("source=%s env=%s service=%s repo=%s kind=%s status=%s ref=%s",
			ev.Source, strings.Join(ev.Envs(), ","), strings.Join(ev.Services(), ","), ev.Repo, ev.Kind, ev.Status, ev.Ref),
	}
	if ev.URL != "" {
		e.Link = &atomLink{Href: ev.URL}
	}
	return e
}
