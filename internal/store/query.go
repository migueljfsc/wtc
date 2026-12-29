package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

const (
	defaultLimit = 100
	maxLimit     = 1000
)

// ErrInvalidCursor marks a malformed pagination cursor — client input error,
// not a storage failure. Handlers map it to 400.
var ErrInvalidCursor = errors.New("invalid cursor")

// eventColumns is the canonical select list scanEvent expects.
const eventColumns = `id, ts, ingested_at, source, kind, status, env, cluster,
	namespace, service, repo, owner, actor, ref, artifact, title, url,
	duration_ms, dedup_key, payload, facts, places`

// aggColumns is eventColumns for queries that read a whole window: facts are left
// out, and the payload is kept only where the image bumps live, or the commit that a
// Flux object is annotated with or has its chart from, or how often something was tried.
// The raw bodies are most of a row, and aggregations never look at them.
const aggColumns = withoutBodies + `, NULL, places`

// commitColumns is aggColumns with the facts of commits, which name the files.
const commitColumns = withoutBodies + `,
	CASE WHEN kind IN ('merge', 'push') THEN facts END, places`

const withoutBodies = `id, ts, ingested_at, source, kind, status, env, cluster,
	namespace, service, repo, owner, actor, ref, artifact, title, url,
	duration_ms, dedup_key,
	CASE WHEN kind IN ('merge', 'push')
		OR source = 'flux' AND payload LIKE '%commit":"%'
		OR title LIKE '%, % times' THEN payload END`

// Filter selects events for ListEvents. Zero values mean "no constraint".
type Filter struct {
	// Facet OR-sets: each is a set of exact values ORed within the facet, and
	// the facets are ANDed together. Empty = unconstrained. github/gitlab/flux/
	// argocd/… or mapping-webhook names for Sources.
	Sources  []string
	Envs     []string
	Clusters []string
	Services []string
	Repos    []string
	Owners   []string
	Kinds    []string // empty = all but reconciles, which change nothing. See also toldTwice
	Statuses []string
	Actors   []string
	Refs     []string // exact git sha / revision set — backs the changeset drill-in
	Query    string   // free-text over title/service/actor/artifact + ref/env/cluster/repo/owner
	Since    time.Time
	Until    time.Time
	Limit    int
	Cursor   string // opaque, from a previous ListEvents call
}

// toldTwice is the condition for a commit that is there as a merged pull request, too, or
// that Flux says it made, by its short sha. These say more, so lists that have them leave the
// commit out. It stays if only the commit is known to be about some place. Two lookups can
// each use the index on ref, while no server does that for one that looks for either.
func (d dialect) toldTwice() string {
	const tellsMore = `(told.places IS NOT NULL OR events.places IS NULL AND events.env IN ('', told.env))`
	told := d.byRef("events AS told")
	return `kind = 'push' AND source <> 'flux' AND ref <> '' AND (
		EXISTS (SELECT 1 FROM ` + told + ` WHERE told.ref = events.ref
			AND told.kind = 'merge' AND told.repo = events.repo AND ` + tellsMore + `) OR
		EXISTS (SELECT 1 FROM ` + told + ` WHERE told.ref = substr(events.ref, 1, 7)
			AND told.kind = 'push' AND told.source = 'flux' AND ` + tellsMore + `))`
}

// byRef makes a database use the index on ref for a table. Postgres takes no hints, and
// finds that out by itself. The others do so until a new version, or another number of refs.
func (d dialect) byRef(table string) string {
	switch d {
	case dialectSQLite:
		return table + " INDEXED BY idx_events_ref"
	case dialectMySQL:
		return table + " FORCE INDEX (idx_events_ref)"
	}
	return table
}

// listed is the condition for what lists and counts have unless they are asked for certain
// kinds.
func (d dialect) listed() string {
	return `kind <> '` + string(model.KindReconcile) + `' AND NOT (` + d.toldTwice() + `)`
}

// ListEvents returns events newest-first (ts DESC, id DESC) with cursor
// pagination. nextCursor is "" when there are no further pages.
func (s *Store) ListEvents(ctx context.Context, f Filter) (events []model.Event, nextCursor string, err error) {
	limit := f.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}

	var conds []string
	var args []any
	add := func(cond string, vals ...any) {
		conds = append(conds, cond)
		args = append(args, vals...)
	}

	// addIn ANDs a `col IN (?,…)` set into the query; empty set = no constraint.
	addIn := func(col string, vals []string) {
		if len(vals) == 0 {
			return
		}
		ph := make([]string, len(vals))
		as := make([]any, len(vals))
		for i, v := range vals {
			ph[i] = "?"
			as[i] = v
		}
		add(col+" IN ("+strings.Join(ph, ", ")+")", as...)
	}
	addIn("source", f.Sources)
	addIn("repo", f.Repos)
	if len(f.Kinds) == 0 {
		add("kind <> ?", string(model.KindReconcile))
	}
	addIn("kind", f.Kinds)
	if len(f.Actors) == 0 && (len(f.Kinds) == 0 || slices.Contains(f.Kinds, string(model.KindMerge))) {
		add("NOT (" + s.dialect.toldTwice() + ")") // whoever wrote a commit may not be who opened the pull request
	}
	addIn("status", f.Statuses)
	addIn("actor", f.Actors)
	addIn("ref", f.Refs)
	if !f.Since.IsZero() {
		add("ts >= ?", model.FormatTS(f.Since))
	}
	if !f.Until.IsZero() {
		add("ts <= ?", model.FormatTS(f.Until))
	}
	if f.Query != "" {
		// Search spans the FTS text columns (title/service/actor/artifact) AND
		// the facet columns ref/env/cluster/repo/owner, so typing a sha, env,
		// cluster or team name in the search box finds its events. Terms are
		// ANDed; each term must match some column.
		for _, term := range strings.Fields(f.Query) {
			cond, vals := s.dialect.search(term)
			add(cond, vals...)
		}
	}
	if f.Cursor != "" {
		ts, id, err := decodeCursor(f.Cursor)
		if err != nil {
			return nil, "", err
		}
		add("(ts < ? OR (ts = ? AND id < ?))", ts, ts, id)
	}

	page := func(columns, from string, conds []string) string {
		q := `SELECT ` + columns + ` FROM ` + from
		if len(conds) > 0 {
			q += " WHERE " + strings.Join(conds, " AND ")
		}
		return q + " ORDER BY ts DESC, id DESC LIMIT ?"
	}
	var q string
	own, places, scoped := AggScope{Envs: f.Envs, Clusters: f.Clusters, Services: f.Services, Owners: f.Owners}.conds(s.dialect)
	if own == "" {
		q = page(eventColumns, "events", conds)
		args = append(args, limit+1) // one extra row to detect a next page
	} else {
		// The page is among the newest that match by themselves and the newest that
		// match by one of their places.
		args = slices.Concat(args, scoped, []any{limit + 1})
		args = slices.Concat(args, args, []any{limit + 1})
		q = page(eventColumns, "events", []string{`id IN (
			SELECT id FROM (` + page("id", "events", append(slices.Clone(conds), own)) + `) AS own UNION
			SELECT id FROM (` + page("id", s.dialect.placedEvents(), append(slices.Clone(conds), places)) + `) AS placed)`})
	}

	rows, err := s.readDB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	events = make([]model.Event, 0, limit)
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, "", err
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("list events: %w", err)
	}

	if len(events) > limit {
		events = events[:limit]
		last := events[len(events)-1]
		nextCursor = encodeCursor(model.FormatTS(last.TS), last.ID)
	}
	return events, nextCursor, nil
}

// search is the condition for events that have a term somewhere, whatever its case.
func (d dialect) search(term string) (cond string, args []any) {
	columns := []string{"ref", "env", "cluster", "repo", "owner", "places"}
	like := " LIKE ?"
	if d == dialectSQLite {
		// The text columns have an index, which finds words by how they begin.
		cond = "rowid IN (SELECT rowid FROM events_fts WHERE events_fts MATCH ?) OR "
		args = append(args, ftsQuery(term))
	} else {
		// No such index on a server (deliberate — the events table is small).
		columns = append(columns, "title", "service", "actor", "artifact")
		like = map[dialect]string{dialectPostgres: " ILIKE ?", dialectMySQL: " COLLATE utf8mb4_unicode_520_ci LIKE ?"}[d]
	}
	for range columns {
		args = append(args, "%"+escapeLike(term)+"%")
	}
	like += ` ESCAPE '\'`
	return "(" + cond + strings.Join(columns, like+" OR ") + like + ")", args
}

func scanEvent(rows *sql.Rows) (model.Event, error) {
	var (
		ev             model.Event
		ts, ingestedAt string
		durationMS     sql.NullInt64
		payload, facts sql.NullString
		places         sql.NullString
	)
	if err := rows.Scan(
		&ev.ID, &ts, &ingestedAt, &ev.Source, &ev.Kind, &ev.Status,
		&ev.Env, &ev.Cluster, &ev.Namespace, &ev.Service, &ev.Repo, &ev.Owner, &ev.Actor,
		&ev.Ref, &ev.Artifact, &ev.Title, &ev.URL,
		&durationMS, &ev.DedupKey, &payload, &facts, &places,
	); err != nil {
		return model.Event{}, fmt.Errorf("scan event: %w", err)
	}

	var err error
	if ev.TS, err = model.ParseTS(ts); err != nil {
		return model.Event{}, err
	}
	if ev.IngestedAt, err = model.ParseTS(ingestedAt); err != nil {
		return model.Event{}, err
	}
	if durationMS.Valid {
		ev.DurationMS = &durationMS.Int64
	}
	ev.Payload = payload.String
	ev.Facts = facts.String
	if ev.Places, err = decodePlaces(places.String); err != nil {
		return model.Event{}, err
	}
	return ev, nil
}

// ftsQuery turns free text into a safe FTS5 prefix query: each term is
// double-quoted (so FTS5 operators/punctuation in user input can't inject
// syntax errors) with a trailing * for prefix matching.
func ftsQuery(q string) string {
	terms := strings.Fields(q)
	quoted := make([]string, 0, len(terms))
	for _, t := range terms {
		quoted = append(quoted, `"`+strings.ReplaceAll(t, `"`, `""`)+`"*`)
	}
	return strings.Join(quoted, " ")
}

// Cursor format: base64url("<stored ts>\x00<id>"). Opaque to clients.
func encodeCursor(ts, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(ts + "\x00" + id))
}

func decodeCursor(c string) (ts, id string, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrInvalidCursor, err)
	}
	ts, id, ok := strings.Cut(string(raw), "\x00")
	if !ok || ts == "" || id == "" {
		return "", "", ErrInvalidCursor
	}
	return ts, id, nil
}
