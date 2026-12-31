package store

import (
	"context"
	"fmt"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// The objects in the clusters that say when they run next.

const (
	reconcilerColumns = `cluster, object, every_ms, heard, expected`

	// Many report every minute. Which one it was matters to nobody.
	reconcilerWrites = 5 * time.Minute
	// Silence of a whole cluster for this long and the shortest interval there means that the
	// messages didn't arrive.
	reconcilerOutage = 30 * time.Minute
)

// Reconcilers returns what is known of them all.
func (s *Store) Reconcilers(ctx context.Context) ([]model.Reconciler, error) {
	return s.reconcilers(ctx, s.readDB, "")
}

func (s *Store) reconcilers(ctx context.Context, db *dbConn, where string, args ...any) ([]model.Reconciler, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+reconcilerColumns+` FROM flux_reconcilers`+where+` ORDER BY cluster, object`, args...)
	if err != nil {
		return nil, fmt.Errorf("read reconcilers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []model.Reconciler
	for rows.Next() {
		var (
			r               model.Reconciler
			every           int64
			heard, expected string
		)
		if err := rows.Scan(&r.Cluster, &r.Object, &every, &heard, &expected); err != nil {
			return nil, fmt.Errorf("scan reconciler: %w", err)
		}
		r.Every = time.Duration(every) * time.Millisecond
		if r.Heard, err = model.ParseTS(heard); err != nil {
			return nil, err
		}
		if r.Expected, err = model.ParseTS(expected); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// NoteReconciler remembers that an object reported, and returns what was known of it before.
// every is 0 if it didn't say when it runs next, and one that never did isn't remembered.
func (s *Store) NoteReconciler(ctx context.Context, cluster, object string, every time.Duration, now time.Time) (before model.Reconciler, err error) {
	known, err := s.reconcilers(ctx, s.writeDB, ` WHERE cluster = ?`, cluster)
	if err != nil {
		return before, err
	}
	before = model.Reconciler{Cluster: cluster, Object: object}
	var last time.Time
	often := every
	for _, k := range known {
		if k.Object == object {
			before = k
		}
		if k.Heard.After(last) {
			last = k.Heard
		}
		if often == 0 || k.Every < often {
			often = k.Every
		}
	}
	r := before
	if r.Every == 0 && every == 0 {
		return before, nil
	}
	outage := len(known) > 0 && now.Sub(last) > reconcilerOutage+often
	if (every == 0 || every == r.Every) && now.Sub(r.Heard) < reconcilerWrites {
		return before, nil
	}
	if every != 0 {
		r.Every = every
	}
	at := model.FormatTS(now)
	if outage {
		if _, err := s.writeDB.ExecContext(ctx, `UPDATE flux_reconcilers SET expected = ? WHERE cluster = ?`, at, cluster); err != nil {
			return before, fmt.Errorf("note the end of an outage in %s: %w", cluster, err)
		}
	}
	if _, err := s.writeDB.ExecContext(ctx, `
INSERT INTO flux_reconcilers (`+reconcilerColumns+`)
VALUES (?, ?, ?, ?, ?)`+s.dialect.orUpdate("cluster, object", "", replace("every_ms", "heard", "expected")),
		cluster, object, r.Every.Milliseconds(), at, at); err != nil {
		return before, fmt.Errorf("note %s: %w", object, err)
	}
	return before, nil
}

// ForgetReconciler is for one that was deleted.
func (s *Store) ForgetReconciler(ctx context.Context, cluster, object string) error {
	if _, err := s.writeDB.ExecContext(ctx, `DELETE FROM flux_reconcilers WHERE cluster = ? AND object = ?`, cluster, object); err != nil {
		return fmt.Errorf("forget %s: %w", object, err)
	}
	return nil
}
