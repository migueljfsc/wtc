//go:build !js

package dsn

import (
	"strings"
	"testing"
)

func TestBackend(t *testing.T) {
	for address, want := range map[string]string{
		"mysql://wtc:pw@db:3306/wtc":                    MySQL,
		"mariadb://wtc:pw@db/wtc":                       MySQL,
		"wtc:pw@tcp(db:3306)/wtc":                       MySQL,
		"wtc:pw@unix(/run/mysqld.sock)/wtc":             MySQL,
		"postgres://wtc:pw@db/wtc":                      Postgres,
		"postgresql://wtc:pw@db/wtc":                    Postgres,
		"host=db user=wtc password=x@tcp dbname=ledger": Postgres,
	} {
		if got := Backend(address); got != want {
			t.Errorf("%s: %s", address, got)
		}
	}
}

func TestParseMySQL(t *testing.T) {
	for address, want := range map[string][5]string{ // user, password, address, database, tls
		"mysql://wtc:p%40ss%2Fw@db.internal/ledger":                {"wtc", "p@ss/w", "db.internal:3306", "ledger", "preferred"},
		"mariadb://wtc@[::1]:3307/ledger?tls=true&timeout=5s":      {"wtc", "", "[::1]:3307", "ledger", "true"},
		"wtc:p@ss/w@tcp(db.internal:3306)/ledger?tls=false":        {"wtc", "p@ss/w", "db.internal:3306", "ledger", "false"},
		"wtc:x@unix(/run/mysqld/mysqld.sock)/ledger":               {"wtc", "x", "/run/mysqld/mysqld.sock", "ledger", "preferred"},
		"mysql://wtc:x@db/ledger?sql_mode=''&clientFoundRows=true": {"wtc", "x", "db:3306", "ledger", "preferred"},
	} {
		cfg, err := ParseMySQL(address)
		if err != nil {
			t.Errorf("%s: %v", address, err)
			continue
		}
		if got := [5]string{cfg.User, cfg.Passwd, cfg.Addr, cfg.DBName, cfg.TLSConfig}; got != want {
			t.Errorf("%s: got %q, want %q", address, got, want)
		}
		if cfg.Params["sql_mode"] != sqlMode || cfg.ClientFoundRows || cfg.Collation != "utf8mb4_bin" {
			t.Errorf("%s changes how the SQL is read: %+v", address, cfg)
		}
	}
}

// The certificate has to be that of the server in the address.
func TestWhoseCertificate(t *testing.T) {
	for _, address := range []string{"mysql://wtc:x@db.internal/ledger?tls=true", "wtc:x@tcp(db.internal:3306)/ledger?tls=true"} {
		cfg, err := ParseMySQL(address)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.TLS != nil && cfg.TLS.ServerName != "db.internal" {
			t.Errorf("%s: expects the certificate of %s", address, cfg.TLS.ServerName)
		}
		if cfg.TLSConfig != "true" {
			t.Errorf("%s: doesn't check the certificate", address)
		}
	}
}

// The error ends up in the log of the server.
func TestErrorsKeepThePassword(t *testing.T) {
	for _, address := range []string{
		"mysql://wtc:hunter2%zz@db/ledger", "mysql://wtc:hunter2@db", "mysql://wtc:hunter2@/ledger", "mysql://wtc:hunter2@db:port/ledger",
		"wtc:hunter2@tcp(db:3306", "wtc:hunter2@tcp(db:3306)/", "mysql://wtc:hunter2@db/ledger?timeout=soon",
	} {
		if cfg, err := ParseMySQL(address); err == nil {
			t.Errorf("%s: read as %+v", address, cfg)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestLocation(t *testing.T) {
	type location struct {
		host     string
		port     int
		database string
	}
	for _, tt := range []struct {
		backend, address string
		want             location
	}{
		{Postgres, "postgres://wtc:x@db.internal:5433/ledger", location{"db.internal", 5433, "ledger"}},
		{MySQL, "mysql://wtc:x@db.internal/ledger", location{"db.internal", 3306, "ledger"}},
		{MySQL, "wtc:x@unix(/run/mysqld.sock)/ledger", location{"/run/mysqld.sock", 0, "ledger"}},
		{MySQL, "mysql://wtc:x@db.internal", location{}},
		{Postgres, "%%%", location{}},
		{SQLite, "./wtc.db", location{}},
	} {
		var got location
		if got.host, got.port, got.database = Location(tt.backend, tt.address); got != tt.want {
			t.Errorf("%s: %+v", tt.address, got)
		}
	}
}
