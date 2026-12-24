//go:build !js

package config

import "github.com/jackc/pgx/v5"

// postgresLocation reads where a DSN points, credentials left out by the real
// parser. A DSN that doesn't parse gives nothing.
func postgresLocation(dsn string) (host string, port int, database string) {
	cc, err := pgx.ParseConfig(dsn)
	if err != nil {
		return "", 0, ""
	}
	return cc.Host, int(cc.Port), cc.Database
}
