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
// can be one for every commit, service and environment, and it changed nothing.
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

	envs, err := s.envs(ctx, time.Time{})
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

	r, err := s.writeDB.ExecContext(ctx, `DELETE FROM events WHERE kind = ? AND ts < ?`,
		string(model.KindReconcile), model.FormatTS(now.Add(-reconcileKeep)))
	if err != nil {
		return res, fmt.Errorf("retain: reconciles: %w", err)
	}
	reconciles, _ := r.RowsAffected()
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

// deleteOld deletes the events before a moment, the first of args, but for those that are
// needed. It goes from the oldest on, because what it leaves after an error has to make
// sense: without its removal, a deploy would count as running. Events that arrive
// meanwhile get their turn in between.
func (s *Store) deleteOld(ctx context.Context, and string, args []any, needed map[string]bool) (deleted int64, err error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id FROM events WHERE ts < ?`+and+` ORDER BY ts, id`, args...)
	if err != nil {
		return 0, fmt.Errorf("find old events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var old []any
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return 0, fmt.Errorf("find old events: %w", err)
		}
		if !needed[id] {
			old = append(old, id)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("find old events: %w", err)
	}
	if len(old) == 0 {
		return 0, nil
	}
	if _, err := s.writeDB.ExecContext(ctx, `
INSERT INTO ledger_state (name, value) VALUES ('complete_since', ?)`+s.dialect.orUpdate("name", "excluded.value > ledger_state.value", replace("value")),
		args[0]); err != nil {
		return 0, fmt.Errorf("note what gets deleted: %w", err)
	}
	for ids := range slices.Chunk(old, retainPage) {
		// One of them may have got news just now.
		r, err := s.writeDB.ExecContext(ctx, `DELETE FROM events WHERE ts < ? AND id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`,
			append([]any{args[0]}, ids...)...)
		if err != nil {
			return deleted, fmt.Errorf("delete: %w", err)
		}
		n, _ := r.RowsAffected()
		deleted += n
	}
	return deleted, nil
}

// CompleteSince returns the moment before which retention has deleted events, but for what
// is still the case. It is zero when nothing was deleted.
func (s *Store) CompleteSince(ctx context.Context) (time.Time, error) {
	var since string
	err := s.readDB.QueryRowContext(ctx, `SELECT value FROM ledger_state WHERE name = 'complete_since'`).Scan(&since)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return time.Time{}, nil
	case err != nil:
		return time.Time{}, fmt.Errorf("how far back the ledger goes: %w", err)
	}
	return model.ParseTS(since)
}
