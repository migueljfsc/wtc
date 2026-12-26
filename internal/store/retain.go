package store

import (
	"context"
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

// Retain deletes events past their retention cutoff, then reclaims freed pages
// via incremental_vacuum (auto_vacuum=INCREMENTAL is set at Open). Rows whose
// env is a preview use previewKeep; everything else — including unmapped env=""
// rows — uses keep. A zero previewKeep falls back to keep.
//
// On sqlite the FTS index stays consistent automatically: the events_fts_ad
// AFTER DELETE trigger removes each deleted row from the index. (Postgres has
// no FTS index — search is ILIKE.)
//
// Runs on writeDB, which is capped at one connection (SetMaxOpenConns(1)), so
// it serializes with the single writer goroutine — no two statements ever hit
// the database concurrently and there is no SQLITE_BUSY to fight.
func (s *Store) Retain(ctx context.Context, now time.Time, keep, previewKeep time.Duration, previews model.Previews) (RetentionResult, error) {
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

	r, err := s.writeDB.ExecContext(ctx, `DELETE FROM events WHERE ts < ?`+in,
		append([]any{model.FormatTS(now.Add(-keep))}, args...)...)
	if err != nil {
		return res, fmt.Errorf("retain: delete: %w", err)
	}
	res.DeletedNormal, _ = r.RowsAffected()

	r, err = s.writeDB.ExecContext(ctx, `DELETE FROM events WHERE kind = ? AND ts < ?`,
		string(model.KindReconcile), model.FormatTS(now.Add(-reconcileKeep)))
	if err != nil {
		return res, fmt.Errorf("retain: reconciles: %w", err)
	}
	reconciles, _ := r.RowsAffected()
	res.DeletedNormal += reconciles

	// Reclaim pages freed by the deletes above (sqlite only — postgres
	// autovacuum handles reclamation). A no-op when nothing was freed.
	if s.dialect == dialectSQLite {
		if _, err := s.writeDB.ExecContext(ctx, `PRAGMA incremental_vacuum`); err != nil {
			return res, fmt.Errorf("retain: incremental_vacuum: %w", err)
		}
	}
	return res, nil
}
