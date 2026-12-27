// Package testdb gives each test a ledger of its own: an SQLite file or, if WTC_TEST_DSN
// has the address of a Postgres, MySQL or MariaDB server, a new database there. The user
// in it must be allowed to create databases.
//
//	docker run -d --rm -e POSTGRES_PASSWORD=wtc -p 55432:5432 postgres:16-alpine
//	WTC_TEST_DSN='postgres://postgres:wtc@localhost:55432/postgres?sslmode=disable' go test ./...
//
//	docker run -d --rm -e MYSQL_ROOT_PASSWORD=wtc -p 53306:3306 mysql:8.4
//	WTC_TEST_DSN='mysql://root:wtc@localhost:53306/mysql' go test ./...
package testdb

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/migueljfsc/wtc/internal/dsn"
)

// New returns what store.Connect takes. The database goes with the test.
func New(t testing.TB) (backend, address string) {
	t.Helper()
	if Backend() == dsn.SQLite {
		return dsn.SQLite, filepath.Join(t.TempDir(), "wtc.db")
	}
	return Backend(), create(t, server())
}

func server() string { return os.Getenv("WTC_TEST_DSN") }

// Backend is the kind of database that New gives.
func Backend() string {
	if server() == "" {
		return dsn.SQLite
	}
	return dsn.Backend(server())
}

// NeedsSQLite skips a test of something that only SQLite does.
func NeedsSQLite(t testing.TB) {
	t.Helper()
	if Backend() != dsn.SQLite {
		t.Skip("only for SQLite")
	}
}
