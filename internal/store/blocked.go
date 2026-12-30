package store

import (
	"context"
	"fmt"

	"github.com/migueljfsc/wtc/internal/model"
)

const blockedColumns = `cluster, object, reason, since, heard, env, service, owner`

// Blocked returns the objects that said that they wait for others, those that went on without
// a word included.
func (s *Store) Blocked(ctx context.Context) ([]model.Blocked, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT `+blockedColumns+` FROM flux_blocked ORDER BY cluster, object`)
	if err != nil {
		return nil, fmt.Errorf("read what is blocked: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []model.Blocked
	for rows.Next() {
		var (
			b            model.Blocked
			since, heard string
		)
		if err := rows.Scan(&b.Cluster, &b.Object, &b.Reason, &since, &heard, &b.Env, &b.Service, &b.Owner); err != nil {
			return nil, fmt.Errorf("scan what is blocked: %w", err)
		}
		if b.Since, err = model.ParseTS(since); err != nil {
			return nil, err
		}
		if b.Heard, err = model.ParseTS(heard); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// NoteBlocked remembers that an object says at b.Heard that it waits. It does so since the first
// time, unless it was silent for a while. Whatever else was silent for that long is forgotten.
func (s *Store) NoteBlocked(ctx context.Context, b model.Blocked) error {
	if _, err := s.writeDB.ExecContext(ctx, `DELETE FROM flux_blocked WHERE heard < ?`, model.FormatTS(b.Heard.Add(-model.BlockedSilence))); err != nil {
		return fmt.Errorf("forget what went on: %w", err)
	}
	at := model.FormatTS(b.Heard)
	if _, err := s.writeDB.ExecContext(ctx, `
INSERT INTO flux_blocked (`+blockedColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`+s.dialect.orUpdate("cluster, object", "", replace("reason", "heard", "env", "service", "owner")),
		b.Cluster, b.Object, b.Reason, at, at, b.Env, b.Service, b.Owner); err != nil {
		return fmt.Errorf("note that %s is blocked: %w", b.Object, err)
	}
	return nil
}

// Unblock is for an object that said something else.
func (s *Store) Unblock(ctx context.Context, cluster, object string) error {
	if _, err := s.writeDB.ExecContext(ctx, `DELETE FROM flux_blocked WHERE cluster = ? AND object = ?`, cluster, object); err != nil {
		return fmt.Errorf("note that %s is not blocked: %w", object, err)
	}
	return nil
}

// UnblockReason is for all that wait for the same, which is there now.
func (s *Store) UnblockReason(ctx context.Context, cluster, reason string) error {
	if _, err := s.writeDB.ExecContext(ctx, `DELETE FROM flux_blocked WHERE cluster = ? AND reason = ?`, cluster, reason); err != nil {
		return fmt.Errorf("note that nothing waits any longer: %w", err)
	}
	return nil
}
