package server

import (
	"cmp"
	stdcsv "encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// "Harden the record" handlers: explain (inference audit), export (take the
// record with you), backup (keep the record safe). All read-side.

// ExplainReport is the /explain/{id} reply: the per-field first-writer-wins
// trace of how an event got its inferred fields.
type ExplainReport struct {
	EventID string `json:"event_id"`
	Title   string `json:"title"`
	Source  string `json:"source"`
	// Recorded is false for rows ingested before the facts migration or via
	// sources that set fields directly (generic/record/wrap) — no guessing.
	Recorded bool                   `json:"facts_recorded"`
	Facts    *normalize.Facts       `json:"facts,omitempty"`
	Traces   []normalize.FieldTrace `json:"traces,omitempty"`
	Notes    []string               `json:"notes,omitempty"`
}

// handleExplain replays the CURRENT rules (DB overrides included) over an
// event's recorded ingest-time facts and reports which rule set each field.
func (s *Server) handleExplain(w http.ResponseWriter, r *http.Request) {
	ev, ok := s.eventByID(w, r, r.PathValue("id"))
	if !ok {
		return
	}

	rep := ExplainReport{EventID: ev.ID, Title: ev.Title, Source: string(ev.Source)}
	if ev.Facts == "" {
		rep.Notes = append(rep.Notes,
			"facts not recorded — the event predates the facts migration, or its source "+
				"(generic/record/wrap) sets fields directly and never runs the rules engine")
		s.writeJSON(w, http.StatusOK, rep)
		return
	}

	facts, preset, err := normalize.DecodeFactsRecord(ev.Facts)
	if err != nil {
		rep.Notes = append(rep.Notes, "stored facts are unreadable: "+err.Error())
		s.writeJSON(w, http.StatusOK, rep)
		return
	}
	traces, err := s.engine.Explain(facts, preset)
	if err != nil {
		s.log.Error("explain", "error", err)
		s.writeError(w, http.StatusInternalServerError, "rules replay error")
		return
	}
	rep.Recorded = true
	rep.Facts = &facts
	rep.Traces = traces

	// The replay ran today's rules; the row was written by ingest-time rules.
	// Surface any divergence instead of letting the trace silently disagree
	// with the stored row.
	for _, t := range traces {
		stored := normalize.FieldValue(ev, t.Field)
		switch {
		case t.Origin == "rule" && stored != t.Value:
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%s: current rules produce %q but the stored row has %q — rules changed since ingest",
				t.Field, t.Value, stored))
		case t.Origin == "unmatched" && stored != "":
			rep.Notes = append(rep.Notes, fmt.Sprintf(
				"%s: stored row has %q but current rules set nothing — rule removed since ingest?",
				t.Field, stored))
		}
	}
	s.writeJSON(w, http.StatusOK, rep)
}

// exportColumns is the stable CSV column order — append-only; never reorder,
// exports are consumed by spreadsheets and audit scripts.
var exportColumns = []string{
	"id", "ts", "ingested_at", "source", "kind", "status", "env", "cluster",
	"namespace", "service", "repo", "actor", "ref", "artifact", "title", "url",
	"duration_ms", "dedup_key", "owner", "places",
}

func exportRow(ev *model.Event) []string {
	dur := ""
	if ev.DurationMS != nil {
		dur = strconv.FormatInt(*ev.DurationMS, 10)
	}
	places := ""
	if len(ev.Places) > 0 {
		b, _ := json.Marshal(ev.Places) // strings only, so it can't fail
		places = string(b)
	}
	return []string{
		ev.ID, model.FormatTS(ev.TS), model.FormatTS(ev.IngestedAt),
		string(ev.Source), string(ev.Kind), string(ev.Status), ev.Env, ev.Cluster,
		ev.Namespace, ev.Service, ev.Repo, ev.Actor, ev.Ref, ev.Artifact,
		ev.Title, ev.URL, dur, ev.DedupKey, ev.Owner, places,
	}
}

// exportPageSize is how many events an export reads at a time, not a cap.
const exportPageSize = 1000

// attachment is a Content-Disposition with a timestamped file name.
func attachment(name, ext string) string {
	return fmt.Sprintf(`attachment; filename="%s-%s.%s"`, name, time.Now().UTC().Format("20060102-150405"), ext)
}

// dropConnection cuts a response off halfway, once its status can't change
// anymore. The client sees a failed transfer instead of a file that looks
// complete.
func (s *Server) dropConnection(w http.ResponseWriter) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		s.log.Error("drop connection", "error", err)
		return
	}
	_ = conn.Close()
}

// handleExport streams the filtered ledger out — "every prod change in Q3".
// Filters mirror /events; ordering is ts DESC (newest first) like every other
// query. CSV carries the flat columns; ndjson/json carry full events
// (payload + facts included). Pages internally so a large range never
// buffers server-side.
func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	f, ok := s.eventFilter(w, r)
	if !ok {
		return
	}
	f.Limit = exportPageSize
	format := cmp.Or(r.URL.Query().Get("format"), "csv")
	if !slices.Contains([]string{"csv", "ndjson", "json"}, format) {
		s.writeError(w, http.StatusBadRequest, "format must be csv, ndjson or json")
		return
	}

	// The first page is read before anything is sent, while a failure can still
	// get a proper answer.
	events, next, err := s.store.ListEvents(r.Context(), f)
	if err != nil {
		s.queryFailed(w, "export", err)
		return
	}

	w.Header().Set("Content-Disposition", attachment("wtc-export", format))
	var write func(*model.Event) error
	var finish func() error

	switch format {
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		cw := stdcsv.NewWriter(w)
		if err := cw.Write(exportColumns); err != nil {
			return // client went away
		}
		write = func(ev *model.Event) error { return cw.Write(exportRow(ev)) }
		finish = func() error { cw.Flush(); return cw.Error() }
	case "ndjson":
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc := json.NewEncoder(w)
		write = func(ev *model.Event) error { return enc.Encode(ev) }
		finish = func() error { return nil }
	case "json":
		w.Header().Set("Content-Type", "application/json")
		first := true
		if _, err := io.WriteString(w, "["); err != nil {
			return
		}
		write = func(ev *model.Event) error {
			sep := ",\n"
			if first {
				sep, first = "", false
			}
			b, err := json.Marshal(ev)
			if err != nil {
				return err
			}
			_, err = io.WriteString(w, sep+string(b))
			return err
		}
		finish = func() error { _, err := io.WriteString(w, "]\n"); return err }
	}

	for {
		for i := range events {
			if err := write(&events[i]); err != nil {
				return // client went away
			}
		}
		if next == "" {
			break
		}
		f.Cursor = next
		if events, next, err = s.store.ListEvents(r.Context(), f); err != nil {
			s.log.Error("export", "error", err)
			s.dropConnection(w)
			return
		}
	}
	if err := finish(); err != nil {
		s.log.Error("export finish", "error", err)
	}
}

// handleBackup streams a consistent point-in-time snapshot of the sqlite
// ledger, taken while serving. The CLI never opens the DB and may be remote, so
// the server takes it. Postgres deployments back up with pg_dump — see
// docs/setup/backup.md.
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	snapshot, err := s.store.Backup(r.Context())
	if err != nil {
		if errors.Is(err, store.ErrBackupUnsupported) {
			s.writeError(w, http.StatusNotImplemented,
				"backup is for the sqlite backend — back up postgres with pg_dump (docs/setup/backup.md)")
			return
		}
		s.log.Error("backup", "error", err)
		s.writeError(w, http.StatusInternalServerError, "backup error")
		return
	}
	defer func() { _ = snapshot.Close() }()
	info, err := snapshot.Stat()
	if err != nil {
		s.log.Error("backup stat", "error", err)
		s.writeError(w, http.StatusInternalServerError, "backup error")
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Content-Disposition", attachment("wtc", "db"))
	if _, err := io.Copy(w, snapshot); err != nil {
		s.log.Error("backup stream", "error", err) // client went away mid-copy
	}
}
