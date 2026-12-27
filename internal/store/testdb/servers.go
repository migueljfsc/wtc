//go:build !js

package testdb

import (
	"database/sql"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib" // registers "pgx"

	"github.com/migueljfsc/wtc/internal/dsn"
	"github.com/migueljfsc/wtc/internal/model"
)

// A server in a new container takes a while to start.
var (
	started  sync.Once
	errStart error
)

func create(t testing.TB, server string) string {
	t.Helper()
	u, err := url.Parse(server)
	if err != nil {
		t.Fatal("WTC_TEST_DSN is no URL")
	}
	db, err := connect(server)
	if err != nil {
		t.Fatal(err)
	}
	started.Do(func() {
		for range 60 {
			if errStart = db.Ping(); errStart == nil {
				return
			}
			time.Sleep(time.Second)
		}
	})
	if errStart != nil {
		t.Fatalf("connect to the server in WTC_TEST_DSN: %v", errStart)
	}
	name := "wtc_test_" + strings.ToLower(model.NewID())
	stmt := "CREATE DATABASE " + name
	if dsn.Backend(server) == dsn.MySQL {
		stmt += " CHARACTER SET latin1" // as old servers do by default
	}
	if _, err := db.Exec(stmt); err != nil {
		t.Fatalf("create a database for the test: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP DATABASE " + name); err != nil {
			t.Errorf("drop the test's database: %v", err)
		}
		_ = db.Close()
	})
	u.Path = "/" + name
	return u.String()
}

func connect(server string) (*sql.DB, error) {
	if dsn.Backend(server) == dsn.Postgres {
		return sql.Open("pgx", server)
	}
	cfg, err := dsn.ParseMySQL(server)
	if err != nil {
		return nil, err
	}
	c, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(c), nil
}
