package store

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"
	"strings"

	"github.com/migueljfsc/wtc/internal/dsn"
)

// dialect is the kind of database. Queries are written for all of them, with `?` for
// values, which dbConn turns into what Postgres wants. Where they do differ, the code
// asks for the dialect.
type dialect string

const (
	dialectSQLite   dialect = dsn.SQLite
	dialectPostgres dialect = dsn.Postgres
	dialectMySQL    dialect = dsn.MySQL // and MariaDB
)

// assignment is the new value of a column, in terms of excluded.column, which is the
// value that couldn't be inserted, and table.column, which is the one that is stored.
type assignment struct{ column, value string }

// replace sets columns to the values that couldn't be inserted.
func replace(columns ...string) []assignment {
	set := make([]assignment, len(columns))
	for i, c := range columns {
		set[i] = assignment{c, "excluded." + c}
	}
	return set
}

var excluded = regexp.MustCompile(`excluded\.(\w+)`)

// orUpdate ends an INSERT of a row whose key can be there already: then it changes that
// row, if the condition holds ("" = always). MySQL sees the new value of a column in the
// assignments after it, so a column that the condition reads must be set last.
func (d dialect) orUpdate(key, when string, set []assignment) string {
	list := make([]string, len(set))
	for i, a := range set {
		if d == dialectMySQL && when != "" {
			a.value = "CASE WHEN " + when + " THEN " + a.value + " ELSE " + a.column + " END"
		}
		list[i] = a.column + " = " + a.value
	}
	if d == dialectMySQL {
		return " ON DUPLICATE KEY UPDATE " + excluded.ReplaceAllString(strings.Join(list, ", "), "VALUES($1)")
	}
	if when != "" {
		when = " WHERE " + when
	}
	return " ON CONFLICT(" + key + ") DO UPDATE SET " + strings.Join(list, ", ") + when
}

// orSkip ends an INSERT of a row that can be there already, and then stays as it is. It
// takes any column of the table.
func (d dialect) orSkip(column string) string {
	if d == dialectMySQL {
		return " ON DUPLICATE KEY UPDATE " + column + " = " + column
	}
	return " ON CONFLICT DO NOTHING"
}

// dbConn wraps *sql.DB so postgres gets `?`→`$n` placeholder rebinding without
// touching any call site. The others get their queries untouched.
type dbConn struct {
	*sql.DB
	d dialect
}

func (c *dbConn) rebind(query string) string {
	if c.d != dialectPostgres {
		return query
	}
	return rebind(query)
}

// rebind rewrites `?` placeholders as `$1..$n`, skipping single-quoted string
// literals (none of our queries put ? inside one, but cheap insurance).
func rebind(query string) string {
	var b strings.Builder
	b.Grow(len(query) + 8)
	n := 0
	inString := false
	for i := 0; i < len(query); i++ {
		ch := query[i]
		switch {
		case ch == '\'':
			inString = !inString
			b.WriteByte(ch)
		case ch == '?' && !inString:
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}

func (c *dbConn) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return c.DB.QueryContext(ctx, c.rebind(query), args...)
}

func (c *dbConn) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return c.DB.QueryRowContext(ctx, c.rebind(query), args...)
}

func (c *dbConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.DB.ExecContext(ctx, c.rebind(query), args...)
}

func (c *dbConn) Prepare(query string) (*sql.Stmt, error) {
	return c.DB.Prepare(c.rebind(query))
}
