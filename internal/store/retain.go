package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// RetentionResult reports what a single Retain pass deleted.
type RetentionResult struct {
	DeletedNormal   int64 `json:"deleted_normal"`
	DeletedPreviews int64 `json:"deleted_previews"`
}

// reconcileKeep is how long a reconcile stays, unless the rest is kept for less. There
// can be one for every commit, service and environment, and it changed nothing. Only those
// that tell which commits a deploy brought stay as long as the rest, see telling.
const reconcileKeep = 30 * 24 * time.Hour

// retainPage is how many events are deleted at once.
const retainPage = 500

// Retain deletes events past their retention cutoff, then reclaims freed pages
// via incremental_vacuum (auto_vacuum=INCREMENTAL is set at Open). Rows whose
// env is a preview use previewKeep; everything else — including unmapped env=""
// rows — uses keep, unless its id is among the needed. A zero previewKeep falls back to
// keep.
//
// On sqlite the FTS index stays consistent automatically: the events_fts_ad
// AFTER DELETE trigger removes each deleted row from the index. (Servers have
// no such index.)
//
// Runs on writeDB, which is capped at one connection (SetMaxOpenConns(1)), so
// it serializes with the single writer goroutine — no two statements ever hit
// the database concurrently and there is no SQLITE_BUSY to fight.
func (s *Store) Retain(ctx context.Context, now time.Time, keep, previewKeep time.Duration, previews model.Previews, needed map[string]bool) (RetentionResult, error) {
	var res RetentionResult
	if keep <= 0 {
		return res, fmt.Errorf("retain: keep must be positive, got %s", keep)
	}

	envs, err := s.Envs(ctx, time.Time{})
	if err != nil {
		return res, err
	}
	envs = slices.DeleteFunc(envs, func(env string) bool { return !previews.Match(env) })
	var in string // the previews
	args := make([]any, len(envs), len(envs)+1)
	if len(envs) > 0 {
		in = ` AND env%s IN (?` + strings.Repeat(",?", len(envs)-1) + `)`
		for i, env := range envs {
			args[i] = env
		}
		if previewKeep <= 0 {
			previewKeep = keep
		}
		r, err := s.writeDB.ExecContext(ctx, `DELETE FROM events WHERE ts < ?`+fmt.Sprintf(in, ""),
			append([]any{model.FormatTS(now.Add(-previewKeep))}, args...)...)
		if err != nil {
			return res, fmt.Errorf("retain: previews: %w", err)
		}
		res.DeletedPreviews, _ = r.RowsAffected()
		in = fmt.Sprintf(in, " NOT")
	}

	if res.DeletedNormal, err = s.deleteOld(ctx, in, append([]any{model.FormatTS(now.Add(-keep))}, args...), needed); err != nil {
		return res, fmt.Errorf("retain: %w", err)
	}

	telling, err := s.telling(ctx)
	if err != nil {
		return res, fmt.Errorf("retain: reconciles: %w", err)
	}
	idle, before := ` AND kind = 'reconcile'`, model.FormatTS(now.Add(-reconcileKeep))
	old, err := s.oldEvents(ctx, idle, []any{before}, telling)
	if err != nil {
		return res, fmt.Errorf("retain: reconciles: %w", err)
	}
	reconciles, err := s.deleteEvents(ctx, before, old)
	if err != nil {
		return res, fmt.Errorf("retain: reconciles: %w", err)
	}
	res.DeletedNormal += reconciles

	// Reclaim pages freed by the deletes above (sqlite only — servers do so by
	// themselves). A no-op when nothing was freed.
	if s.dialect == dialectSQLite {
		if _, err := s.writeDB.ExecContext(ctx, `PRAGMA incremental_vacuum`); err != nil {
			return res, fmt.Errorf("retain: incremental_vacuum: %w", err)
		}
	}
	return res, nil
}

// telling finds the reconciles that say what a deploy brought, by their ids. They are the
// latest of an object before each of its deploys and now, and the first in a cluster that is
// about a commit.
func (s *Store) telling(ctx context.Context) (map[string]bool, error) {
	rows, err := s.readDB.QueryContext(ctx, `
SELECT id, dedup_key, env, cluster, kind, ref FROM events
WHERE source = 'flux' AND (`+deploying+` OR kind = 'reconcile') AND status = 'succeeded' AND ref <> ''
ORDER BY ts, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	type got struct{ env, cluster, ref string }
	first, last, out := map[got]bool{}, map[string]string{}, map[string]bool{}
	for rows.Next() {
		var id, key string
		var g got
		var kind model.Kind
		if err := rows.Scan(&id, &key, &g.env, &g.cluster, &kind, &g.ref); err != nil {
			return nil, err
		}
		object := fluxObject(key, g.cluster)
		if kind == model.KindReconcile {
			out[id] = !first[g]
			last[object] = id
		} else if before := last[object]; before != "" {
			out[before] = true
		}
		first[g] = true
	}
	for _, id := range last {
		out[id] = true
	}
	return out, rows.Err()
}

// deleteOld deletes the events before a moment, the first of args, but for those that are
// needed.
func (s *Store) deleteOld(ctx context.Context, and string, args []any, needed map[string]bool) (deleted int64, err error) {
	old, err := s.oldEvents(ctx, and, args, needed)
	if err != nil || len(old) == 0 {
		return 0, err
	}
	if _, err := s.writeDB.ExecContext(ctx, `
INSERT INTO ledger_state (name, value) VALUES ('complete_since', ?)`+s.dialect.orUpdate("name", "excluded.value > ledger_state.value", replace("value")),
		args[0]); err != nil {
		return 0, fmt.Errorf("note what gets deleted: %w", err)
	}
	return s.deleteEvents(ctx, args[0], old)
}

// oldEvents lists those before a moment, the first of args, that aren't needed, oldest first.
func (s *Store) oldEvents(ctx context.Context, and string, args []any, needed map[string]bool) ([]any, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id FROM events WHERE ts < ?`+and+` ORDER BY ts, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("find old events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var old []any
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("find old events: %w", err)
		}
		if !needed[id] {
			old = append(old, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("find old events: %w", err)
	}
	return old, nil
}

// deleteEvents deletes the events with these ids. It goes from the oldest on, because what it
// leaves after an error has to make sense: without its removal, a deploy would count as
// running. Events that arrive meanwhile get their turn in between.
func (s *Store) deleteEvents(ctx context.Context, before any, old []any) (deleted int64, err error) {
	for ids := range slices.Chunk(old, retainPage) {
		// One of them may have got news just now.
		r, err := s.writeDB.ExecContext(ctx, `DELETE FROM events WHERE ts < ? AND id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`,
			append([]any{before}, ids...)...)
		if err != nil {
			return deleted, fmt.Errorf("delete: %w", err)
		}
		n, _ := r.RowsAffected()
		deleted += n
	}
	return deleted, nil
}

// Began returns when the first event arrived that the ledger has, and now if it has none.
func (s *Store) Began(ctx context.Context) (time.Time, error) {
	var first sql.NullString
	if err := s.readDB.QueryRowContext(ctx, `SELECT MIN(ingested_at) FROM events`).Scan(&first); err != nil {
		return time.Time{}, fmt.Errorf("when the ledger began: %w", err)
	}
	if !first.Valid {
		return time.Now(), nil
	}
	return model.ParseTS(first.String)
}

// DigestSent returns when the last digest was made that was posted, zero if there was none.
func (s *Store) DigestSent(ctx context.Context) (time.Time, error) {
	return s.moment(ctx, "digest_sent")
}

// NoteDigest remembers it.
func (s *Store) NoteDigest(ctx context.Context, at time.Time) error {
	if _, err := s.writeDB.ExecContext(ctx, `
INSERT INTO ledger_state (name, value) VALUES ('digest_sent', ?)`+s.dialect.orUpdate("name", "", replace("value")),
		model.FormatTS(at)); err != nil {
		return fmt.Errorf("note the digest: %w", err)
	}
	return nil
}

// CompleteSince returns the moment before which retention has deleted events, but for what
// is still the case. It is zero when nothing was deleted.
func (s *Store) CompleteSince(ctx context.Context) (time.Time, error) {
	return s.moment(ctx, "complete_since")
}

// moment reads one from ledger_state, zero if it isn't there.
func (s *Store) moment(ctx context.Context, name string) (time.Time, error) {
	var at string
	err := s.readDB.QueryRowContext(ctx, `SELECT value FROM ledger_state WHERE name = ?`, name).Scan(&at)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return time.Time{}, nil
	case err != nil:
		return time.Time{}, fmt.Errorf("%s: %w", name, err)
	}
	return model.ParseTS(at)
}
