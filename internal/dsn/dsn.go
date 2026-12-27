// Package dsn reads the addresses of database servers. They hold passwords, so errors
// never repeat one.
package dsn

import "strings"

// The databases that can hold a ledger, as storage.backend names them.
const (
	SQLite   = "sqlite"
	Postgres = "postgres"
	MySQL    = "mysql" // and MariaDB
)

// Backend tells which kind of server an address is for. MySQL has two ways to write one:
// mysql://user:password@host:3306/database and user:password@tcp(host:3306)/database.
func Backend(address string) string {
	scheme, _, isURL := strings.Cut(address, "://")
	if isURL && (scheme == "mysql" || scheme == "mariadb") ||
		!isURL && (strings.Contains(address, "@tcp(") || strings.Contains(address, "@unix(")) {
		return MySQL
	}
	return Postgres
}
