package github

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// counted answers as GitHub does: what the client has already costs nothing. It counts
// the answers that do.
type counted struct {
	next http.Handler
	paid []string
}

func (c *counted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := httptest.NewRecorder()
	c.next.ServeHTTP(rec, r)
	etag := fmt.Sprintf(`W/"%x"`, sha256.Sum256(rec.Body.Bytes()))
	if rec.Code == http.StatusOK && r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	c.paid = append(c.paid, strings.TrimPrefix(r.URL.Path, "/repos/"+pagedRepo))
	w.Header().Set("ETag", etag)
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

// sweeps returns what the answers of the next sweep cost.
func (g *pagedGitHub) sweeps(p *Poller) string {
	g.count.paid = nil
	p.Sweep(context.Background())
	return strings.Join(g.count.paid, " ")
}

func pr(n int, at time.Time) map[string]any {
	return map[string]any{"number": n, "title": "t", "merged_at": stamp(at), "updated_at": stamp(at), "merge_commit_sha": fmt.Sprintf("%040d", n)}
}

func commit(n int, at time.Time) map[string]any {
	return map[string]any{"sha": fmt.Sprintf("%040d", n), "commit": map[string]any{"message": "m", "committer": map[string]any{"date": stamp(at)}}}
}

func TestPollerPaysOnlyForWhatChanged(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{
		runs:    []map[string]any{run(2, now.Add(-10*time.Minute), "completed"), run(1, now.Add(-6*time.Hour), "waiting")},
		prs:     []map[string]any{pr(1, now.Add(-20*time.Minute))},
		commits: []map[string]any{commit(1, now.Add(-20*time.Minute))},
	}
	p, st := g.poller(t)
	p.Sweep(t.Context())
	p.Sweep(t.Context()) // begins later than the first one did, now that there are events
	if paid := g.sweeps(p); paid != "" {
		t.Errorf("nothing changed, but paid for %s", paid)
	}

	g.commits = append([]map[string]any{commit(2, now.Add(-5*time.Minute))}, g.commits...)
	if paid := g.sweeps(p); paid != "/commits" {
		t.Errorf("one commit: paid for %q", paid)
	}
	if n := countKind(t, st, model.KindPush); n != 2 {
		t.Errorf("%d commits, want 2", n)
	}

	// A run that waited for its approval.
	g.runs[1] = run(1, now.Add(-6*time.Hour), "completed")
	if paid := g.sweeps(p); !strings.Contains(paid, "/actions/runs/1/attempts/1") {
		t.Errorf("a run ended: paid for %q", paid)
	}
	if open, _, err := st.ListEvents(t.Context(), store.Filter{Statuses: []string{"started"}}); err != nil || len(open) != 0 {
		t.Errorf("still marked as started: %+v, %v", open, err)
	}

	// Other rules say something else about the same answers.
	g.sweeps(p)
	g.sweeps(p)
	engine, err := normalize.NewEngine([]normalize.Rule{{Match: normalize.RuleMatch{Repo: pagedRepo}, Set: normalize.RuleSet{Service: "api"}}})
	if err != nil {
		t.Fatal(err)
	}
	p.Engine.Swap(engine)
	if paid := g.sweeps(p); paid != "/actions/runs /pulls /commits" {
		t.Errorf("new rules: paid for %q", paid)
	}
	if paid := g.sweeps(p); paid != "" {
		t.Errorf("after that: paid for %q", paid)
	}
}

// A repo that nothing happens in has no watermark to begin at.
func TestPollerPaysOnceForAQuietRepo(t *testing.T) {
	g := &pagedGitHub{}
	p, _ := g.poller(t)
	if paid := g.sweeps(p); paid != "/actions/runs /pulls /commits" {
		t.Errorf("first: paid for %q", paid)
	}
	time.Sleep(1100 * time.Millisecond) // the API counts in seconds
	if paid := g.sweeps(p); paid != "" {
		t.Errorf("then: paid for %q", paid)
	}
}

// An answer isn't done with while something about it is missing.
func TestPollerReadsAgainWhatItCouldNotFinish(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{prs: []map[string]any{pr(1, now.Add(-20*time.Minute))}, filesFail: http.StatusBadGateway}
	p, st := g.poller(t)
	p.Sweep(t.Context())
	for range 2 {
		if paid := g.sweeps(p); paid != "/pulls /pulls/1/files" {
			t.Errorf("no files yet: paid for %q", paid)
		}
	}
	g.filesFail = 0
	g.sweeps(p)
	if paid := g.sweeps(p); paid != "" {
		t.Errorf("all there: paid for %q", paid)
	}
	if n := countKind(t, st, model.KindMerge); n != 1 {
		t.Errorf("%d merges, want 1", n)
	}
}

// At the limit, a merge isn't stored without its files: they are read after the wait.
func TestPollerStoresNoHalfReadMergeAtTheLimit(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{prs: []map[string]any{pr(2, now.Add(-10*time.Minute)), pr(1, now.Add(-20*time.Minute))}, filesFail: http.StatusTooManyRequests}
	p, st := g.poller(t)
	if paid := g.sweeps(p); paid != "/actions/runs /pulls /pulls/2/files" {
		t.Errorf("paid for %q", paid)
	}
	if n := countKind(t, st, model.KindMerge); n != 0 {
		t.Errorf("%d merges, want none yet", n)
	}
}
