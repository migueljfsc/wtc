//go:build !js

package store

import (
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver (pure Go)
	_ "modernc.org/sqlite"             // registers the "sqlite" driver (pure Go, no CGO)
)
