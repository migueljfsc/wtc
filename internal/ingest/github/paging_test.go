package github

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/poll"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

const pagedRepo = "acme/api"

// pagedGitHub serves lists the way GitHub does: newest first, one page at a
// time, and never more than 1000 runs for one `created` search.
type pagedGitHub struct {
	runs    []map[string]any
	prs     []map[string]any
	commits []map[string]any
	tags    []map[string]any
	files   map[string][]map[string]any // of the commits, by sha

	deployments []map[string]any
	statuses    map[string][]map[string]any // of the deployments, by id

	calls map[string]int
	count *counted

	filesFail int  // status that files are refused with
	empty     bool // nobody has pushed to the repo yet
}

func (g *pagedGitHub) start(t *testing.T) *httptest.Server {
	t.Helper()
	g.calls = map[string]int{}
	page := func(r *http.Request, items []map[string]any) []map[string]any {
		g.calls[r.URL.Path]++
		q := r.URL.Query()
		size, _ := strconv.Atoi(q.Get("per_page"))
		n, _ := strconv.Atoi(q.Get("page"))
		from := max(n-1, 0) * size
		if from >= len(items) {
			return []map[string]any{}
		}
		return items[from:min(from+size, len(items))]
	}
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }

	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/"+pagedRepo+"/actions/runs", func(w http.ResponseWriter, r *http.Request) {
		since, until := "", "9999"
		if created := r.URL.Query().Get("created"); strings.HasPrefix(created, ">=") {
			since = created[2:]
		} else {
			since, until, _ = strings.Cut(created, "..")
		}
		found := []map[string]any{}
		for _, run := range g.runs {
			if at := run["created_at"].(string); at >= since && at <= until && len(found) < 1000 {
				found = append(found, run)
			}
		}
		reply(w, map[string]any{"total_count": len(found), "workflow_runs": page(r, found)})
	})
	mux.HandleFunc("GET /repos/"+pagedRepo+"/actions/runs/{id}/attempts/{attempt}", func(w http.ResponseWriter, r *http.Request) {
		g.calls["attempt"]++
		for _, run := range g.runs {
			if fmt.Sprint(run["id"]) == r.PathValue("id") {
				reply(w, run)
				return
			}
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("GET /repos/"+pagedRepo+"/pulls", func(w http.ResponseWriter, r *http.Request) { reply(w, page(r, g.prs)) })
	mux.HandleFunc("GET /repos/"+pagedRepo+"/pulls/{n}/files", func(w http.ResponseWriter, _ *http.Request) {
		if g.filesFail != 0 {
			w.WriteHeader(g.filesFail)
			return
		}
		reply(w, []any{})
	})
	mux.HandleFunc("GET /repos/"+pagedRepo+"/commits", func(w http.ResponseWriter, r *http.Request) {
		if g.empty {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"message":"Git Repository is empty.","documentation_url":"https://docs.github.com/rest/commits/commits#list-commits","status":"409"}`))
			return
		}
		reply(w, page(r, g.commits))
	})
	mux.HandleFunc("GET /repos/"+pagedRepo+"/commits/{sha}", func(w http.ResponseWriter, r *http.Request) {
		if g.filesFail != 0 {
			w.WriteHeader(g.filesFail)
			return
		}
		reply(w, map[string]any{"sha": r.PathValue("sha"), "files": g.files[r.PathValue("sha")]})
	})
	mux.HandleFunc("GET /repos/"+pagedRepo+"/tags", func(w http.ResponseWriter, r *http.Request) { reply(w, page(r, g.tags)) })
	mux.HandleFunc("GET /repos/"+pagedRepo+"/deployments", func(w http.ResponseWriter, r *http.Request) { reply(w, page(r, g.deployments)) })
	mux.HandleFunc("GET /repos/"+pagedRepo+"/deployments/{id}", func(w http.ResponseWriter, r *http.Request) {
		for _, d := range g.deployments {
			if fmt.Sprint(d["id"]) == r.PathValue("id") {
				reply(w, d)
				return
			}
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("GET /repos/"+pagedRepo+"/deployments/{id}/statuses", func(w http.ResponseWriter, r *http.Request) {
		if !slices.ContainsFunc(g.deployments, func(d map[string]any) bool { return fmt.Sprint(d["id"]) == r.PathValue("id") }) {
			http.NotFound(w, r)
			return
		}
		reply(w, append([]map[string]any{}, g.statuses[r.PathValue("id")]...))
	})
	mux.HandleFunc("GET /repos/"+pagedRepo+"/actions/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"id": 7, "name": "deploy-" + r.PathValue("id")})
	})
	g.count = &counted{next: mux}
	srv := httptest.NewServer(g.count)
	t.Cleanup(srv.Close)
	return srv
}

func (g *pagedGitHub) poller(t *testing.T) (*Poller, *store.Store) {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	engine, _ := normalize.NewEngine(nil)
	return NewPoller(NewClient("t", g.start(t).URL), st, normalize.NewEngineHolder(engine),
		[]string{pagedRepo}, time.Minute, 30*24*time.Hour, "", slog.New(slog.DiscardHandler)), st
}

func stamp(ts time.Time) string { return ts.UTC().Format(time.RFC3339) }

func run(id int, created time.Time, status string) map[string]any {
	return map[string]any{
		"id": id, "run_attempt": 1, "name": "build", "status": status, "conclusion": "success",
		"created_at": stamp(created), "run_started_at": stamp(created), "updated_at": stamp(created.Add(time.Minute)),
		"repository": map[string]any{"full_name": pagedRepo},
	}
}

func countKind(t *testing.T, st *store.Store, kind model.Kind) int {
	t.Helper()
	evs, err := st.EventsInWindow(context.Background(), time.Time{}, time.Now().Add(24*time.Hour), []model.Kind{kind})
	if err != nil {
		t.Fatal(err)
	}
	return len(evs)
}

// The watermark moves to the newest item, so whatever a sweep doesn't read on
// later pages is never asked for again.
func TestPollerReadsEveryPage(t *testing.T) {
	now := time.Now().Add(-time.Hour).Truncate(time.Second)
	g := &pagedGitHub{}
	for i := range 1250 { // more than one `created` search returns
		g.runs = append(g.runs, run(i+1, now.Add(-time.Duration(i)*time.Minute), "completed"))
	}
	for i := range 130 {
		at := stamp(now.Add(-time.Duration(i) * time.Minute))
		g.prs = append(g.prs, map[string]any{"number": i + 1, "title": "t", "merged_at": at, "updated_at": at, "merge_commit_sha": fmt.Sprintf("%040d", i)})
	}
	for i := range 250 {
		g.commits = append(g.commits, map[string]any{"sha": fmt.Sprintf("%040d", i), "commit": map[string]any{
			"message": "m", "committer": map[string]any{"date": stamp(now.Add(-time.Duration(i) * time.Minute))},
		}})
	}
	p, st := g.poller(t)
	p.Sweep(context.Background())

	for kind, want := range map[model.Kind]int{model.KindBuild: 1250, model.KindMerge: 130, model.KindPush: 250} {
		if got := countKind(t, st, kind); got != want {
			t.Errorf("%s: stored %d, want %d", kind, got, want)
		}
	}
}

// GitHub can't filter PRs by date. A repo with a long history must not be read
// from end to end on every sweep.
func TestPollerStopsAtOldPRs(t *testing.T) {
	g := &pagedGitHub{}
	for i := range 1000 {
		at := stamp(time.Now().Add(-40*24*time.Hour - time.Duration(i)*time.Hour))
		g.prs = append(g.prs, map[string]any{"number": i + 1, "title": "t", "merged_at": at, "updated_at": at, "merge_commit_sha": "x"})
	}
	p, st := g.poller(t)
	p.Sweep(context.Background())
	if got := g.calls["/repos/"+pagedRepo+"/pulls"]; got != 1 {
		t.Errorf("asked for %d pages of old PRs, want 1", got)
	}
	if got := countKind(t, st, model.KindMerge); got != 0 {
		t.Errorf("stored %d PRs from before the window", got)
	}
}

// GitHub answers with an error when a repo has no commits. There is nothing wrong with it.
func TestPollerReadsEmptyRepos(t *testing.T) {
	g := &pagedGitHub{empty: true}
	p, st := g.poller(t)
	p.Status = poll.NewStatus()
	p.Sweep(t.Context())
	if h := p.Status.Health(); len(h) != 1 || len(h[0].Repos) != 0 {
		t.Errorf("an empty repo fails: %+v", h)
	}
	g.empty, g.commits = false, []map[string]any{commit(1, time.Now().Add(-time.Minute))}
	p.Sweep(t.Context())
	if got := countKind(t, st, model.KindPush); got != 1 {
		t.Errorf("stored %d commits, want the first one", got)
	}
}

// A run that waits hours for an approval is older than what a sweep lists by
// the time it ends. It must still end in wtc.
func TestPollerFinishesLongRuns(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	quick := run(2, now.Add(-2*time.Minute), "completed")
	g := &pagedGitHub{runs: []map[string]any{quick, run(1, now.Add(-6*time.Hour), "in_progress")}}
	p, st := g.poller(t)
	p.Sweep(context.Background()) // the quick run moves the watermark past the long one

	done := run(1, now.Add(-6*time.Hour), "completed")
	done["updated_at"] = stamp(now)
	g.runs = []map[string]any{quick, done}
	p.Sweep(context.Background())

	open, _, err := st.ListEvents(context.Background(), store.Filter{Statuses: []string{"started"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 0 {
		t.Errorf("%d run still marked as started, want none", len(open))
	}
	if got := countKind(t, st, model.KindBuild); got != 2 {
		t.Errorf("stored %d builds, want 2", got)
	}
}

// Commit dates come from the author's machine. One from the future must not
// push the watermark there, or nothing is polled until that day.
func TestPollerIgnoresFutureDates(t *testing.T) {
	g := &pagedGitHub{commits: []map[string]any{{"sha": "a1b2c3d", "commit": map[string]any{
		"message": "wrong clock", "committer": map[string]any{"date": "2038-01-01T00:00:00Z"},
	}}}}
	p, st := g.poller(t)
	p.Sweep(context.Background())
	mark, err := st.PollWatermark(context.Background(), pagedRepo, "commits")
	if err != nil {
		t.Fatal(err)
	}
	if mark.After(time.Now()) {
		t.Errorf("watermark = %s, want no later than now", mark)
	}
}
