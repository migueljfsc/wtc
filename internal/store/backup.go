package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrBackupUnsupported marks a snapshot request against a non-sqlite backend.
// Postgres deployments back up with pg_dump / managed snapshots — out of
// wtc's hands (docs/setup/backup.md).
var ErrBackupUnsupported = errors.New("backup: only the sqlite backend supports snapshots")

// Backup takes a consistent point-in-time snapshot of the sqlite ledger and
// returns it open for reading. VACUUM INTO is WAL-safe while serving, and the
// copy comes out compacted; it runs on the read pool so the single writer is
// never blocked.
//
// The snapshot is written next to the ledger, in a directory only this user can
// open: the container image has no temp directory, and the ledger's volume is the
// one place known to be writable. It is already unlinked when Backup returns, so
// closing it frees the space.
func (s *Store) Backup(ctx context.Context) (*os.File, error) {
	if s.dialect != dialectSQLite {
		return nil, ErrBackupUnsupported
	}
	dir, err := os.MkdirTemp(s.dir, ".wtc-backup-*")
	if err != nil {
		return nil, fmt.Errorf("backup dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	path := filepath.Join(dir, "snapshot.db")
	if _, err := s.readDB.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return nil, fmt.Errorf("vacuum into: %w", err)
	}
	f, err := os.Open(path) //nolint:gosec // path is built above
	if err != nil {
		return nil, fmt.Errorf("open snapshot: %w", err)
	}
	return f, nil
}
