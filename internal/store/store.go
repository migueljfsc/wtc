// Package store owns database access: open/pragmas, embedded migrations, a
// single-writer goroutine consuming an ingest channel, and a read pool for
// queries. Backends: embedded SQLite (default — nothing outside `wtc serve`
// opens the DB file) and, for a pod without a volume, a Postgres, MySQL or
// MariaDB server.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/model"
)

const busyTimeoutMS = 5000

// optimizeEvery is how many writes pass between two looks at the statistics.
const optimizeEvery = 1000

// readConnLifetime bounds how long queries are planned on old statistics, which
// SQLite reads once per connection.
const readConnLifetime = 10 * time.Minute

// idleConnTime is less than what servers, and whatever is on the way to them, wait before
// they drop a connection that nothing uses.
const idleConnTime = time.Minute

// ErrStoreClosed is returned by Ingest once Close has begun. Callers may
// treat it as a retryable condition (the daemon is shutting down).
var ErrStoreClosed = errors.New("store is closed")

// Store is the single owner of the database.
type Store struct {
	dialect dialect
	dir     string // of the sqlite file; "" for a server
	writeDB *dbConn
	readDB  *dbConn
	writeCh chan writeReq
	wg      sync.WaitGroup

	// mu guards closed. Sends on writeCh happen under RLock; Close flips
	// closed under Lock, so no send can be in flight when writeCh closes.
	mu     sync.RWMutex
	closed bool

	upsertStmt    *sql.Stmt
	idByDedupStmt *sql.Stmt

	broadcast *broadcaster // fans new and changed events out to SSE subscribers

	gitTagsVersion atomic.Int64

	// onChange are called from the writer for every stored
	// NEW row and every status-changing upsert — never for a
	// rank-suppressed redelivery, which is what makes notifications naturally
	// idempotent on (event id, status). They receive the post-merge row
	// (payload/facts omitted) and must not block. Set via OnChange before
	// serving starts.
	onChange []func(ev model.Event, transitioned bool)
}

type writeReq struct {
	ev   *model.Event
	resp chan writeResp
}

type writeResp struct {
	id      string
	deduped bool
	// transitioned is true when the upsert's UPDATE arm applied to an existing
	// row. The rank guard makes that equivalent to "status changed": an update
	// runs only on a strict rank increase, and equal statuses have equal rank.
	transitioned bool
	// corrected is true when the row changed although its status is the same.
	corrected bool
	// merged is the post-upsert row (payload/facts omitted) — identity fields
	// follow the non-empty-wins merge, so subscribers match what the ledger
	// now says, not just what the triggering delivery carried. Valid only when
	// the statement returned a row (new insert or applied update).
	merged model.Event
	err    error
}

func sqliteDSN(path string, readOnly bool) string {
	pragmas := url.Values{}
	pragmas.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS))
	pragmas.Add("_pragma", "journal_mode(WAL)")
	pragmas.Add("_pragma", "synchronous(NORMAL)")
	if readOnly {
		pragmas.Set("mode", "ro")
	} else {
		// Must be set before the first table is created to take effect;
		// harmless no-op afterwards. Powers the retention job's
		// incremental_vacuum.
		pragmas.Add("_pragma", "auto_vacuum(INCREMENTAL)")
	}
	return "file:" + path + "?" + pragmas.Encode()
}

// insertSQL has a place for every column.
const insertSQL = `
INSERT INTO events (` + eventColumns + `)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// mergedColumns are what subscribers hear about: all but payload and facts.
const mergedColumns = `id, ts, ingested_at, source, kind, status, env, cluster, namespace,
	service, repo, owner, actor, ref, artifact, title, url, duration_ms, dedup_key, places`

// upsertSQL implements the SPEC §1 rule: one row per logical change, keyed by
// dedup_key. An update applies only when the incoming status STRICTLY
// outranks the stored one, so a replayed or stale event of equal
// rank never regresses status or moves ts backward. Identity fields, payload,
// url, and duration_ms follow non-empty-wins merge semantics: a later event
// enriches the row but can never blank out what an earlier event recorded.
// source is identity, and so is kind: the first event wins. But what changed nothing in
// the end becomes a reconcile.
func (d dialect) upsertSQL() string {
	set := replace("ts")
	// The number in the title of an alert is the one that set it off.
	set = append(set, assignment{"title", "(CASE WHEN events.kind = '" + string(model.KindAlert) + "' THEN events.title ELSE excluded.title END)"})
	set = append(set, assignment{"kind", "(CASE WHEN excluded.kind = '" + string(model.KindReconcile) + "' THEN excluded.kind ELSE events.kind END)"})
	for _, c := range []string{"duration_ms", "payload", "places"} {
		set = append(set, assignment{c, "coalesce(excluded." + c + ", events." + c + ")"})
	}
	for _, c := range []string{"facts", "url", "env", "cluster", "namespace", "service", "repo", "owner", "actor", "ref", "artifact"} {
		set = append(set, assignment{c, "coalesce(nullif(excluded." + c + ", ''), events." + c + ")"})
	}
	set = append(set, replace("status")...)
	upsert := insertSQL + d.orUpdate("dedup_key", rankSQL("excluded.status")+" > "+rankSQL("events.status"), set)
	if d == dialectMySQL {
		return upsert // has no RETURNING
	}
	return upsert + " RETURNING " + mergedColumns
}

// rankSQL is model.StatusRank of a column.
func rankSQL(column string) string {
	sql := "(CASE " + column
	for _, s := range model.Statuses() {
		sql += fmt.Sprintf(" WHEN '%s' THEN %d", s, model.StatusRank(model.Status(s)))
	}
	return sql + " ELSE 0 END)"
}

// fillSQL is for a repeated delivery that knows more of the changed files: a webhook
// tells of a merge, and only the poller reads them. What the rules make of that goes
// before what they made of the repo alone. It isn't news for subscribers.
const fillSQL = `
UPDATE events SET
  payload   = coalesce(?, payload),
  facts     = ?,
  places    = ?,
  env       = coalesce(nullif(?, ''), env),
  cluster   = coalesce(nullif(?, ''), cluster),
  namespace = coalesce(nullif(?, ''), namespace),
  service   = coalesce(nullif(?, ''), service),
  owner     = coalesce(nullif(?, ''), owner)
WHERE dedup_key = ? AND status = ? AND `

// otherBranch marks what was pushed to a branch, as it is stored.
const otherBranch = `,"other_branch":true`

// movedOnSQL is for a repeated delivery that has a commit on the default branch.
const movedOnSQL = `UPDATE events SET facts = replace(facts, '` + otherBranch + `', '') WHERE dedup_key = ? AND facts LIKE '%` + otherBranch + `%'`

// fileFacts are the facts that only the changed files tell, as they are stored.
var fileFacts = []string{`"paths":[`, `"image_bumps":[`, `"files_read":true`}

// knowsMore is the condition for a stored event that lacks some of what facts say about
// the changed files; "" if they say nothing.
func knowsMore(facts string) string {
	var lacks []string
	for _, f := range fileFacts {
		if strings.Contains(facts, f) {
			lacks = append(lacks, `facts NOT LIKE '%`+f+`%'`)
		}
	}
	if len(lacks) == 0 {
		return ""
	}
	return "(" + strings.Join(lacks, " OR ") + ")"
}

// Connect opens the ledger of a backend: address is the path of an SQLite file, or that of
// a database on a server.
func Connect(backend, address string) (*Store, error) {
	switch d := dialect(backend); d {
	case dialectSQLite:
		return Open(address)
	case dialectPostgres, dialectMySQL:
		if address == "" {
			return nil, fmt.Errorf("store: the address of the %s database must not be empty", backend)
		}
		return open(d, address, address)
	default:
		return nil, fmt.Errorf("store: unknown backend %q", backend)
	}
}

// Open opens (creating if needed) the SQLite database at path, applies
// pragmas and migrations, prepares the hot-path statements, and starts the
// writer. This is the default backend — the single-binary story.
func Open(path string) (*Store, error) {
	if path == "" {
		// "file:?..." would open a SQLite private temporary database that
		// silently vanishes on close — never acceptable for a ledger.
		return nil, fmt.Errorf("store: db path must not be empty")
	}
	s, err := open(dialectSQLite, sqliteDSN(path, false), sqliteDSN(path, true))
	if err != nil {
		return nil, err
	}
	s.dir = filepath.Dir(path)
	return s, nil
}

func open(d dialect, writeDSN, readDSN string) (*Store, error) {
	rawWrite, err := d.connect(writeDSN)
	if err != nil {
		return nil, fmt.Errorf("open write db: %w", err)
	}
	// Single writer: one connection, one goroutine. On sqlite this is what
	// prevents SQLITE_BUSY fights; on a server it keeps write ordering
	// identical so that all backends behave the same.
	rawWrite.SetMaxOpenConns(1)
	writeDB := &dbConn{DB: rawWrite, d: d}

	if err := writeDB.Ping(); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("connect to the %s database: %w", d, err)
	}
	if err := migrate(writeDB, d); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}

	optimize(writeDB)

	upsertStmt, err := writeDB.Prepare(d.upsertSQL())
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("prepare upsert: %w", err)
	}
	idByDedupStmt, err := writeDB.Prepare(`SELECT id FROM events WHERE dedup_key = ?`)
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("prepare id lookup: %w", err)
	}

	rawRead, err := d.connect(readDSN)
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("open read db: %w", err)
	}
	rawRead.SetMaxOpenConns(8)
	rawRead.SetConnMaxLifetime(readConnLifetime)
	if d != dialectSQLite {
		rawWrite.SetConnMaxIdleTime(idleConnTime)
		rawRead.SetConnMaxIdleTime(idleConnTime)
	}

	s := &Store{
		dialect:       d,
		writeDB:       writeDB,
		readDB:        &dbConn{DB: rawRead, d: d},
		writeCh:       make(chan writeReq, 256),
		upsertStmt:    upsertStmt,
		idByDedupStmt: idByDedupStmt,
		broadcast:     newBroadcaster(),
	}
	s.wg.Add(1)
	go s.writer()
	return s, nil
}

// Close stops accepting new events, drains the writer, and closes both
// handles. Safe to call with Ingest still running concurrently: late callers
// get ErrStoreClosed instead of racing the channel close. Idempotent.
func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	// No sender can be mid-send here: sends hold RLock, and we held Lock
	// while flipping closed.
	close(s.writeCh)
	s.wg.Wait()

	_ = s.upsertStmt.Close()
	_ = s.idByDedupStmt.Close()
	rerr := s.readDB.Close()
	werr := s.writeDB.Close()
	if werr != nil {
		return fmt.Errorf("close write db: %w", werr)
	}
	if rerr != nil {
		return fmt.Errorf("close read db: %w", rerr)
	}
	return nil
}

// OnChange has fn called for new events and those whose status changes, except for
// reconciles and what ran before wtc heard of it. Call it before any Ingest runs (serve.go wires it ahead of the HTTP
// listener and pollers); fn must be non-blocking.
func (s *Store) OnChange(fn func(ev model.Event, transitioned bool)) {
	s.onChange = append(s.onChange, fn)
}

func (s *Store) changed(ev model.Event, transitioned bool) {
	for _, fn := range s.onChange {
		fn(ev, transitioned)
	}
}

// optimize refreshes the statistics SQLite picks an index by, for tables that
// changed a lot in size; otherwise it does next to nothing. Without them it reads
// all deploys to find those of one service. The mask includes tables this
// connection never queried, and samples large ones. Servers do this by themselves.
// Failing only costs speed, so it isn't an error.
func optimize(db *dbConn) {
	if db.d == dialectSQLite {
		_, _ = db.ExecContext(context.Background(), `PRAGMA optimize=0x10012`)
	}
}

func (s *Store) writer() {
	defer s.wg.Done()
	writes := 0
	for req := range s.writeCh {
		metrics.WritesWaiting.Dec()
		start := time.Now()
		r := s.upsert(req.ev)
		metrics.WriteDuration.Observe(time.Since(start).Seconds())
		if writes++; writes%optimizeEvery == 0 {
			optimize(s.writeDB)
		}
		if r.err == nil {
			s.announce(req.ev.Source, r)
		} else {
			metrics.WriteErrors.Inc()
		}
		req.resp <- r
	}
}

// announce tells everyone interested about a stored event. It runs on the writer,
// not in Ingest: a caller that gave up waiting doesn't undo the write, and its
// retry would count as a duplicate that nobody hears about.
func (s *Store) announce(source model.Source, r writeResp) {
	if r.deduped {
		metrics.Deduped.WithLabelValues(string(source)).Inc()
	} else {
		metrics.Ingested.WithLabelValues(string(source)).Inc()
	}
	// New rows and status changes only: poller sweeps and redeliveries that
	// change nothing must neither flood live views nor notify again.
	if r.deduped && !r.transitioned {
		if r.corrected {
			s.broadcast.publish(r.merged)
		}
		return
	}
	reconcile := r.merged.Kind == model.KindReconcile
	if reconcile && !r.transitioned {
		return
	}
	s.broadcast.publish(r.merged) // of a reconcile, too: it may have been something else until now
	if !reconcile && !r.merged.WasThere() {
		s.changed(r.merged, r.transitioned)
	}
}

// Ingest stores ev (validated) through the single-writer goroutine. Returns
// the canonical row id — the original row's id when dedup_key already existed
// — and whether the event was deduplicated onto an existing row.
func (s *Store) Ingest(ctx context.Context, ev *model.Event) (id string, deduped bool, err error) {
	if err := ev.Validate(); err != nil {
		return "", false, err
	}
	req := writeReq{ev: ev, resp: make(chan writeResp, 1)}

	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return "", false, ErrStoreClosed
	}
	metrics.WritesWaiting.Inc()
	select {
	case s.writeCh <- req:
		s.mu.RUnlock()
	case <-ctx.Done():
		s.mu.RUnlock()
		metrics.WritesWaiting.Dec()
		return "", false, fmt.Errorf("ingest enqueue: %w", ctx.Err())
	}

	// The writer replies to every request it received before the channel
	// closed (resp is buffered), so this cannot leak.
	select {
	case r := <-req.resp:
		return r.id, r.deduped, r.err
	case <-ctx.Done():
		return "", false, fmt.Errorf("ingest wait: %w", ctx.Err())
	}
}

func (s *Store) upsert(ev *model.Event) writeResp {
	var payload, facts any
	places, err := encodePlaces(ev.Places)
	if err != nil {
		return writeResp{err: err}
	}
	if ev.Payload != "" {
		payload = ev.Payload
	}
	if ev.Facts != "" {
		facts = ev.Facts
	}

	var (
		merged         model.Event
		ts, ingestedAt string
		durationMS     sql.NullInt64
		allPlaces      sql.NullString
	)
	err = s.put(ev.DedupKey,
		ev.ID, model.FormatTS(ev.TS), model.FormatTS(ev.IngestedAt),
		string(ev.Source), string(ev.Kind), string(ev.Status),
		ev.Env, ev.Cluster, ev.Namespace, ev.Service, ev.Repo, ev.Owner, ev.Actor,
		ev.Ref, ev.Artifact, ev.Title, ev.URL,
		ev.DurationMS, ev.DedupKey, payload, facts, places,
	)(
		&merged.ID, &ts, &ingestedAt, &merged.Source, &merged.Kind, &merged.Status,
		&merged.Env, &merged.Cluster, &merged.Namespace, &merged.Service,
		&merged.Repo, &merged.Owner, &merged.Actor, &merged.Ref, &merged.Artifact,
		&merged.Title, &merged.URL, &durationMS, &merged.DedupKey, &allPlaces,
	)

	switch {
	case err == nil:
		if merged.TS, err = model.ParseTS(ts); err != nil {
			return writeResp{err: err}
		}
		if merged.IngestedAt, err = model.ParseTS(ingestedAt); err != nil {
			return writeResp{err: err}
		}
		if merged.Places, err = decodePlaces(allPlaces.String); err != nil {
			return writeResp{err: err}
		}
		if durationMS.Valid {
			merged.DurationMS = &durationMS.Int64
		}
		deduped := merged.ID != ev.ID
		return writeResp{id: merged.ID, deduped: deduped, transitioned: deduped, merged: merged}
	case errors.Is(err, sql.ErrNoRows):
		// Conflict, and the rank guard suppressed the update: the stored row
		// is authoritative. Fetch its id to report the dedup.
		var storedID string
		if err := s.idByDedupStmt.QueryRow(ev.DedupKey).Scan(&storedID); err != nil {
			return writeResp{err: fmt.Errorf("read back event id: %w", err)}
		}
		if more := knowsMore(ev.Facts); more != "" {
			if _, err := s.writeDB.ExecContext(context.Background(), fillSQL+more, payload, facts, places, ev.Env, ev.Cluster, ev.Namespace,
				ev.Service, ev.Owner, ev.DedupKey, string(ev.Status)); err != nil {
				return writeResp{err: fmt.Errorf("fill event: %w", err)}
			}
		}
		if ev.Kind == model.KindPush && ev.Facts != "" && !strings.Contains(ev.Facts, otherBranch) {
			if _, err := s.writeDB.ExecContext(context.Background(), movedOnSQL, ev.DedupKey); err != nil {
				return writeResp{err: fmt.Errorf("move commit to the default branch: %w", err)}
			}
		}
		if ev.Kind == model.KindAlert {
			return s.overrule(storedID, ev)
		}
		return writeResp{id: storedID, deduped: true}
	default:
		return writeResp{err: fmt.Errorf("upsert event: %w", err)}
	}
}

// overrule replaces somebody's word that an alert is over with what its source reports
// after that: that it still fires, or when it ended.
func (s *Store) overrule(id string, ev *model.Event) writeResp {
	same := writeResp{id: id, deduped: true}
	stored, err := s.EventByID(context.Background(), id)
	if err != nil {
		return writeResp{err: fmt.Errorf("read alert %s: %w", id, err)}
	}
	if _, ended := stored.EndedByHand(); !ended {
		return same
	}
	if _, again := ev.EndedByHand(); again {
		return same
	}
	was := stored.Status
	stored.ReportedAs(ev)
	if _, err := s.writeDB.ExecContext(context.Background(), `UPDATE events SET ts = ?, status = ?, duration_ms = ?, payload = ? WHERE id = ?`,
		model.FormatTS(stored.TS), string(stored.Status), stored.DurationMS, stored.Payload, id); err != nil {
		return writeResp{err: fmt.Errorf("correct alert %s: %w", id, err)}
	}
	stored.Payload, stored.Facts = "", ""
	return writeResp{id: id, deduped: true, transitioned: stored.Status != was, corrected: true, merged: *stored}
}

// put runs the upsert, and returns what scans the merged row. That fails with
// sql.ErrNoRows if the stored event is at least as far as the new one.
func (s *Store) put(key string, values ...any) (scan func(...any) error) {
	if s.dialect != dialectMySQL {
		return s.upsertStmt.QueryRow(values...).Scan
	}
	r, err := s.upsertStmt.Exec(values...)
	if err != nil {
		return func(...any) error { return err }
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return func(...any) error { return sql.ErrNoRows }
	}
	return s.writeDB.QueryRowContext(context.Background(), `SELECT `+mergedColumns+` FROM events WHERE dedup_key = ?`, key).Scan
}
