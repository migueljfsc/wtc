package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"math"
	"strings"
	"syscall/js"
)

// The live demo runs wtc in the visitor's browser, where modernc.org/sqlite
// can't be built. This driver hands the same SQL to SQLite's own browser build
// instead, which the page loads as globalThis.sqlite3. Ledgers are in memory and
// last as long as the page.
func init() { sql.Register("sqlite", &jsDriver{ledgers: map[string]js.Value{}}) }

func (d dialect) connect(address string) (*sql.DB, error) { return sql.Open(string(d), address) }

type jsDriver struct{ ledgers map[string]js.Value }

// Open gives every connection to a path the same SQLite handle: there is one
// thread, and a statement runs to its end before another can start.
func (d *jsDriver) Open(dsn string) (driver.Conn, error) {
	// The pragmas in the dsn are about files and locks, which don't exist here.
	path, _, _ := strings.Cut(strings.TrimPrefix(dsn, "file:"), "?")
	db, ok := d.ledgers[path]
	if !ok {
		var err error
		if db, err = catch(func() js.Value {
			return js.Global().Get("sqlite3").Get("oo1").Get("DB").New(":memory:")
		}); err != nil {
			return nil, err
		}
		d.ledgers[path] = db
	}
	return &jsConn{db: db}, nil
}

type jsConn struct{ db js.Value }

func (c *jsConn) Prepare(query string) (driver.Stmt, error) { return &jsStmt{c, query}, nil }
func (c *jsConn) Close() error                              { return nil }

func (c *jsConn) Begin() (driver.Tx, error) {
	_, _, err := c.run("BEGIN", nil)
	return c, err
}

func (c *jsConn) Commit() error {
	_, _, err := c.run("COMMIT", nil)
	return err
}

func (c *jsConn) Rollback() error {
	_, _, err := c.run("ROLLBACK", nil)
	return err
}

func (c *jsConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if _, _, err := c.run(query, args); err != nil {
		return nil, err
	}
	return driver.RowsAffected(c.db.Call("changes").Int()), nil
}

func (c *jsConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	columns, rows, err := c.run(query, args)
	if err != nil {
		return nil, err
	}
	names := make([]string, columns.Length())
	for i := range names {
		names[i] = columns.Index(i).String()
	}
	return &jsRows{names: names, rows: rows}, nil
}

// run executes one or more statements and reads every row they return.
func (c *jsConn) run(query string, args []driver.NamedValue) (columns, rows js.Value, err error) {
	bind := make([]any, len(args))
	for i, a := range args {
		if bind[i], err = toJS(a.Value); err != nil {
			return columns, rows, fmt.Errorf("argument %d: %w", i+1, err)
		}
	}
	columns, rows = js.ValueOf([]any{}), js.ValueOf([]any{})
	_, err = catch(func() js.Value {
		return c.db.Call("exec", map[string]any{
			"sql": query, "bind": bind, "rowMode": "array", "columnNames": columns, "resultRows": rows,
		})
	})
	return columns, rows, err
}

type jsStmt struct {
	conn  *jsConn
	query string
}

func (s *jsStmt) Close() error  { return nil }
func (s *jsStmt) NumInput() int { return -1 }

func (s *jsStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.conn.ExecContext(context.Background(), s.query, named(args))
}

func (s *jsStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.conn.QueryContext(context.Background(), s.query, named(args))
}

func named(args []driver.Value) []driver.NamedValue {
	out := make([]driver.NamedValue, len(args))
	for i, v := range args {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return out
}

type jsRows struct {
	names []string
	rows  js.Value
	next  int
}

func (r *jsRows) Columns() []string { return r.names }
func (r *jsRows) Close() error      { return nil }

func (r *jsRows) Next(dest []driver.Value) error {
	if r.next >= r.rows.Length() {
		return io.EOF
	}
	row := r.rows.Index(r.next)
	r.next++
	for i := range dest {
		dest[i] = fromJS(row.Index(i))
	}
	return nil
}

func toJS(v driver.Value) (any, error) {
	switch v := v.(type) {
	case nil, bool, float64, string:
		return v, nil
	case int64:
		return float64(v), nil // JS has one number type, exact up to 2^53
	case []byte:
		if v == nil {
			return nil, nil
		}
		b := js.Global().Get("Uint8Array").New(len(v))
		js.CopyBytesToJS(b, v)
		return b, nil
	default:
		return nil, fmt.Errorf("unsupported type %T", v)
	}
}

func fromJS(v js.Value) driver.Value {
	switch v.Type() {
	case js.TypeNumber:
		if f := v.Float(); f != math.Trunc(f) {
			return f
		}
		return int64(v.Float())
	case js.TypeString:
		return v.String()
	case js.TypeObject: // a blob
		b := make([]byte, v.Length())
		js.CopyBytesToGo(b, v)
		return b
	default:
		return nil
	}
}

// catch turns an exception thrown by SQLite into an error.
func catch(f func() js.Value) (v js.Value, err error) {
	defer func() {
		switch e := recover().(type) {
		case nil:
		case js.Error:
			err = e
		default:
			panic(e)
		}
	}()
	return f(), nil
}
