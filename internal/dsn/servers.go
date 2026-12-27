//go:build !js

package dsn

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
)

var errMySQL = errors.New("not the address of a MySQL server; write mysql://user:password@host:3306/database, with special characters in the password percent-encoded")

// sqlMode makes MySQL read the SQL that is written for all databases: "x" is a name,
// || joins text, and \ is a character like any other. Values that don't fit are errors.
const sqlMode = `'ANSI_QUOTES,PIPES_AS_CONCAT,NO_BACKSLASH_ESCAPES,STRICT_ALL_TABLES'`

// ParseMySQL reads the address of a MySQL or MariaDB server. Unless it says otherwise,
// the connection is encrypted if the server can do that, as with Postgres.
func ParseMySQL(address string) (*mysql.Config, error) {
	native := address
	var u *url.URL
	if strings.Contains(address, "://") {
		var err error
		if u, err = url.Parse(address); err != nil || u.Host == "" {
			return nil, errMySQL
		}
		native = "/?" + u.RawQuery
	}
	cfg, err := mysql.ParseDSN(native)
	if err != nil {
		return nil, errMySQL
	}
	if u != nil {
		cfg.User = u.User.Username()
		cfg.Passwd, _ = u.User.Password()
		cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(u.Hostname(), portOr(u.Port(), "3306"))
		cfg.DBName = strings.TrimPrefix(u.Path, "/")
		cfg.TLS = nil // made for the host that the options alone had; the driver makes another
	}
	if cfg.DBName == "" {
		return nil, errMySQL
	}
	if cfg.TLSConfig == "" {
		cfg.TLSConfig = "preferred"
	}
	// What an update affects is what it changed, which tells whether it did anything.
	cfg.ClientFoundRows = false
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	cfg.Params["sql_mode"] = sqlMode
	if err := cfg.Apply(mysql.Charset("utf8mb4", "utf8mb4_bin")); err != nil {
		return nil, errMySQL
	}
	return cfg, nil
}

func portOr(port, standard string) string {
	if port == "" {
		return standard
	}
	return port
}

// Location is where an address points, without its credentials. One that can't be read
// gives nothing.
func Location(backend, address string) (host string, port int, database string) {
	switch backend {
	case Postgres:
		cfg, err := pgx.ParseConfig(address)
		if err != nil {
			return "", 0, ""
		}
		return cfg.Host, int(cfg.Port), cfg.Database
	case MySQL:
		cfg, err := ParseMySQL(address)
		if err != nil {
			return "", 0, ""
		}
		host, p, err := net.SplitHostPort(cfg.Addr)
		if err != nil {
			return cfg.Addr, 0, cfg.DBName // a socket
		}
		port, _ = strconv.Atoi(p)
		return host, port, cfg.DBName
	}
	return "", 0, ""
}
