//go:build !js

package store

import (
	"database/sql"

	"github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver (pure Go)
	_ "modernc.org/sqlite"             // registers the "sqlite" driver (pure Go, no CGO)

	"github.com/migueljfsc/wtc/internal/dsn"
)

func (d dialect) connect(address string) (*sql.DB, error) {
	switch d {
	case dialectPostgres:
		return sql.Open("pgx", address)
	case dialectMySQL:
		cfg, err := dsn.ParseMySQL(address)
		if err != nil {
			return nil, err
		}
		c, err := mysql.NewConnector(cfg)
		if err != nil {
			return nil, err
		}
		return sql.OpenDB(c), nil
	default:
		return sql.Open("sqlite", address)
	}
}
