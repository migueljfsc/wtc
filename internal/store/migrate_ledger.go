package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/migueljfsc/wtc/internal/dsn"
)

// MigrateResult reports what a ledger migration copied.
type MigrateResult struct {
	Events        int64 `json:"events"`
	EventsSkipped int64 `json:"events_skipped"` // already present (re-run)
	Watermarks    int64 `json:"watermarks"`
	Overrides     int64 `json:"overrides"`
}

// MigrateLedger copies a sqlite ledger into the database of a server (a one-shot
// switch-over): events, poller watermarks, and DB-backed config overrides.
// The tables are created (migrations run) if absent. Idempotent — rows that are
// there already stay, so an interrupted run can simply be re-run. The sqlite file is
// opened read-only; run with `wtc serve` stopped so the copy is a consistent final
// snapshot.
//
// This is the one deliberate exception to "the CLI never opens the DB file":
// an offline admin operation on a stopped ledger, exactly like serve itself.
func MigrateLedger(ctx context.Context, sqlitePath, address string) (*MigrateResult, error) {
	src, err := dialectSQLite.connect(sqliteDSN(sqlitePath, true))
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", sqlitePath, err)
	}
	defer func() { _ = src.Close() }()
	// Fail fast on a missing/empty file rather than at first row.
	var n int64
	if err := src.QueryRowContext(ctx, `SELECT COUNT(*) FROM events`).Scan(&n); err != nil {
		return nil, fmt.Errorf("read sqlite events (is %s a wtc ledger?): %w", sqlitePath, err)
	}

	dst, err := Connect(dsn.Backend(address), address) // runs its migrations
	if err != nil {
		return nil, err
	}
	defer func() { _ = dst.Close() }()

	res := &MigrateResult{}
	if err := copyEvents(ctx, src, dst.writeDB, res); err != nil {
		return nil, err
	}
	// The file can be from a version that stored removals as deploys.
	removals, err := migrationsFS.ReadFile("migrations/postgres/0010_removals.sql")
	if err != nil {
		return nil, fmt.Errorf("read migration: %w", err)
	}
	if _, err := dst.writeDB.ExecContext(ctx, string(removals)); err != nil {
		return nil, fmt.Errorf("mark removals: %w", err)
	}
	if err := copyTable(ctx, src, dst.writeDB, "github_poll_state", "repo, resource, watermark, updated_at", &res.Watermarks); err != nil {
		return nil, err
	}
	if err := copyTable(ctx, src, dst.writeDB, "config_overrides", `"key", value, updated_at`, &res.Overrides); err != nil {
		return nil, err
	}
	// A ledger that this version hasn't served yet doesn't have all of these.
	for _, t := range []struct{ name, columns, latest string }{
		{"flux_releases", releaseColumns, "prior_at"},
		{"ledger_state", "name, value", "value"},
		{"flux_reconcilers", reconcilerColumns, "expected"},
		{"flux_blocked", blockedColumns, "owner"},
		{"git_tags", gitTagColumns, "commit_sha"},
	} {
		if err := src.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, t.name, t.latest).Scan(&n); err != nil {
			return nil, fmt.Errorf("read sqlite tables: %w", err)
		}
		if n > 0 {
			var rows int64 // nothing a person would count
			if err := copyTable(ctx, src, dst.writeDB, t.name, t.columns, &rows); err != nil {
				return nil, err
			}
		}
	}
	return res, nil
}

func copyEvents(ctx context.Context, src *sql.DB, dst *dbConn, res *MigrateResult) error {
	rows, err := src.QueryContext(ctx, `SELECT `+eventColumns+` FROM events ORDER BY ts`)
	if err != nil {
		return fmt.Errorf("read sqlite events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	tx, err := dst.Begin()
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	ins, err := tx.Prepare(dst.rebind(insertSQL + dst.d.orSkip("id")))
	if err != nil {
		return fmt.Errorf("prepare insert: %w", err)
	}
	defer func() { _ = ins.Close() }()

	for rows.Next() {
		// Scan raw column values — no Event round-trip, so rows that predate
		// today's validation rules still copy verbatim.
		var (
			id, ts, ingestedAt, source, kind, status             string
			env, cluster, namespace, service, repo, owner, actor string
			ref, artifact, title, url, dedupKey                  string
			durationMS                                           sql.NullInt64
			payload, facts, places                               sql.NullString
		)
		if err := rows.Scan(&id, &ts, &ingestedAt, &source, &kind, &status,
			&env, &cluster, &namespace, &service, &repo, &owner, &actor,
			&ref, &artifact, &title, &url, &durationMS, &dedupKey, &payload, &facts, &places); err != nil {
			return fmt.Errorf("scan sqlite event: %w", err)
		}
		r, err := ins.ExecContext(ctx, id, ts, ingestedAt, source, kind, status,
			env, cluster, namespace, service, repo, owner, actor,
			ref, artifact, title, url, durationMS, dedupKey, payload, facts, places)
		if err != nil {
			return fmt.Errorf("insert event %s: %w", id, err)
		}
		if inserted, _ := r.RowsAffected(); inserted == 1 {
			res.Events++
		} else {
			res.EventsSkipped++
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read sqlite events: %w", err)
	}
	return tx.Commit()
}

// copyTable copies the rows that aren't there yet, and counts them.
func copyTable(ctx context.Context, src *sql.DB, dst *dbConn, table, columns string, copied *int64) error {
	rows, err := src.QueryContext(ctx, `SELECT `+columns+` FROM `+table)
	if err != nil {
		return fmt.Errorf("read sqlite %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	first, _, _ := strings.Cut(columns, ",")
	cols := strings.Count(columns, ",") + 1
	insert := `INSERT INTO ` + table + ` (` + columns + `) VALUES (?` + strings.Repeat(", ?", cols-1) + `)` + dst.d.orSkip(first)
	vals, ptrs := make([]any, cols), make([]any, cols)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return fmt.Errorf("scan %s: %w", table, err)
		}
		r, err := dst.ExecContext(ctx, insert, vals...)
		if err != nil {
			return fmt.Errorf("insert into %s: %w", table, err)
		}
		if inserted, _ := r.RowsAffected(); inserted == 1 {
			*copied++
		}
	}
	return rows.Err()
}
