package github

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

func child(n int, at time.Time, parents ...int) map[string]any {
	c := commit(n, at)
	before := []map[string]any{}
	for _, p := range parents {
		before = append(before, map[string]any{"sha": fmt.Sprintf("%040d", p)})
	}
	c["parents"] = before
	return c
}

func sha(n int) string { return fmt.Sprintf("%040d", n) }

func stored(t *testing.T, st *store.Store, kind model.Kind) map[string]model.Event {
	t.Helper()
	events, _, err := st.ListEvents(t.Context(), store.Filter{Kinds: []string{string(kind)}})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]model.Event{}
	for _, e := range events {
		out[e.Ref] = e
	}
	return out
}

func byFolder(t *testing.T) *normalize.Engine {
	t.Helper()
	engine, err := normalize.NewEngine([]normalize.Rule{
		{Match: normalize.RuleMatch{Paths: []string{"terraform/staging/**", "overlays/staging/**"}}, Set: normalize.RuleSet{Env: "staging", Service: "platform"}},
		{Match: normalize.RuleMatch{Paths: []string{"terraform/prod/**", "overlays/prod/**"}}, Set: normalize.RuleSet{Env: "prod", Service: "platform"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

// The list of commits names no files. Where nobody opened a pull request, nothing else
// tells them.
func TestPollerReadsTheFilesOfAPush(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	at := func(minutes int) time.Time { return now.Add(-time.Duration(minutes) * time.Minute) }
	g := &pagedGitHub{
		prs: []map[string]any{pr(4, at(20))},
		commits: []map[string]any{
			child(5, at(10), 4),    // pushed
			child(4, at(20), 2, 3), // the merge of the pull request
			child(3, at(25), 1),    // a commit in it
			child(2, at(30), 1),    // pushed
		},
		files: map[string][]map[string]any{
			sha(5): {{"filename": "terraform/staging/nodes.tf", "status": "modified", "patch": "-  count = 5\n+  count = 3"}},
			sha(2): {{"filename": "overlays/prod/k.yaml", "status": "modified", "patch": "-  newTag: v1\n+  newTag: v2"}},
		},
	}
	p, st := g.poller(t)
	p.Engine.Swap(byFolder(t))
	paid := g.sweeps(p)
	for n, want := range map[int]bool{2: true, 3: false, 4: false, 5: true} {
		if got := strings.Contains(paid, "/commits/"+sha(n)); got != want {
			t.Errorf("read the files of commit %d: %v, want %v", n, got, want)
		}
	}
	pushed := stored(t, st, model.KindPush)
	if len(pushed) != 4 {
		t.Fatalf("%d commits, want 4", len(pushed))
	}
	if e := pushed[sha(5)]; e.Env != "staging" || e.Service != "platform" {
		t.Errorf("the change to staging is in %q, %q", e.Env, e.Service)
	}
	if e := pushed[sha(2)]; e.Env != "prod" || e.Payload != `{"image_bumps":[{"file":"overlays/prod/k.yaml","old":"v1","new":"v2","env":"prod","service":"platform"}]}` {
		t.Errorf("the new version in prod: %q %s", e.Env, e.Payload)
	}
	for _, n := range []int{2, 5} {
		if read, err := st.FilesRead(t.Context(), sha(n)); err != nil || !read {
			t.Errorf("commit %d doesn't count as read, %v", n, err)
		}
	}
	if read, err := st.FilesRead(t.Context(), sha(3)); err != nil || read {
		t.Errorf("a commit of the pull request counts as read, %v", err)
	}
	g.sweeps(p)
	if paid := g.sweeps(p); paid != "" {
		t.Errorf("nothing changed, but paid for %s", paid)
	}
}

// Whether a commit was pushed shows on the page before it.
func TestPollerFollowsTheBranchOverPages(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{}
	// Every other commit came with a merge that nobody opened a pull request for.
	for n := 240; n > 0; n -= 2 {
		at := now.Add(-time.Duration(1000-n) * time.Second)
		g.commits = append(g.commits, child(n, at, n-2, n-1), child(n-1, at, n-2))
	}
	p, _ := g.poller(t)
	paid := strings.Fields(g.sweeps(p))
	read := slices.DeleteFunc(paid, func(path string) bool { return !strings.HasPrefix(path, "/commits/") })
	if len(read) != 120 || slices.Contains(read, "/commits/"+sha(139)) || !slices.Contains(read, "/commits/"+sha(140)) {
		t.Errorf("read the files of %d commits, want the 120 on the branch itself", len(read))
	}
}

// A commit without its files is better than none, and they are read later.
func TestPollerStoresAPushWithoutItsFiles(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{
		commits:   []map[string]any{child(1, now.Add(-time.Minute))},
		files:     map[string][]map[string]any{sha(1): {{"filename": "terraform/prod/a.tf"}}},
		filesFail: http.StatusBadGateway,
	}
	p, st := g.poller(t)
	p.Engine.Swap(byFolder(t))
	p.Sweep(t.Context())
	if e, known := stored(t, st, model.KindPush)[sha(1)]; !known || e.Env != "" {
		t.Errorf("without the files: %v %q", known, e.Env)
	}
	p.Sweep(t.Context()) // the list stays the same from now on
	g.filesFail = 0
	p.Sweep(t.Context())
	if e := stored(t, st, model.KindPush)[sha(1)]; e.Env != "prod" {
		t.Errorf("with the files: %q", e.Env)
	}

	g.commits, g.filesFail = append([]map[string]any{child(2, now, 1)}, g.commits...), http.StatusTooManyRequests
	p.Sweep(t.Context())
	if _, known := stored(t, st, model.KindPush)[sha(2)]; known {
		t.Error("stored at the limit, which is before its files can be read")
	}
}

// The webhook of a push names the files, but not what was done to them.
func TestPollerAddsTagsToAPushedCommit(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{
		commits: []map[string]any{child(1, now.Add(-time.Minute))},
		files:   map[string][]map[string]any{sha(1): {{"filename": "overlays/prod/k.yaml", "patch": "-  newTag: v1\n+  newTag: v2"}}},
	}
	p, st := g.poller(t)
	p.Engine.Swap(byFolder(t))
	hook, _ := json.Marshal(map[string]any{
		"ref": "refs/heads/main", "repository": map[string]any{"full_name": pagedRepo, "default_branch": "main"},
		"commits": []any{map[string]any{"id": sha(1), "message": "m", "timestamp": stamp(now.Add(-time.Minute)), "modified": []string{"overlays/prod/k.yaml"}}},
	})
	events, err := ParseWebhook("push", hook, now)
	if err != nil || len(events) != 1 {
		t.Fatal(err, events)
	}
	if err := p.Ingest(t.Context(), events[0]); err != nil {
		t.Fatal(err)
	}
	if read, err := st.FilesRead(t.Context(), sha(1)); err != nil || read {
		t.Errorf("the webhook is enough, %v", err)
	}
	p.Sweep(t.Context())
	if e := stored(t, st, model.KindPush)[sha(1)]; !strings.Contains(e.Payload, `"new":"v2"`) {
		t.Errorf("no version: %s", e.Payload)
	}
}

// Golden shape test: a commit as GitHub returns it by itself.
func TestGoldenCommitFiles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(fixtureDir, "commit_files.json"))
	if err != nil {
		t.Fatal(err)
	}
	change, err := commitChange(raw)
	if err != nil || change.Truncated || len(change.Files) != 2 {
		t.Fatalf("%+v, %v", change, err)
	}
	if f := change.Files[1]; f.Name != "deploy/helm/wtc/Chart.yaml" || !strings.Contains(f.Diff, "+version: 0.90.1") {
		t.Errorf("%+v", f)
	}
}

// GitHub lists 300 files of a commit at most. One that moved is gone from where it was.
func TestCommitFilesAreNotAll(t *testing.T) {
	files := []map[string]any{{"filename": "overlays/prod/k.yaml", "previous_filename": "overlays/staging/k.yaml", "status": "renamed"}}
	parse := func() (names map[string]bool, truncated bool) {
		raw, _ := json.Marshal(map[string]any{"files": files})
		change, err := commitChange(raw)
		if err != nil {
			t.Fatal(err)
		}
		names = map[string]bool{}
		for _, f := range change.Files {
			names[f.Name] = true
		}
		return names, change.Truncated
	}
	if names, truncated := parse(); truncated || !names["overlays/prod/k.yaml"] || !names["overlays/staging/k.yaml"] {
		t.Errorf("%v %v", slices.Sorted(maps.Keys(names)), truncated)
	}
	for n := range 299 {
		files = append(files, map[string]any{"filename": fmt.Sprint(n)})
	}
	if _, truncated := parse(); !truncated {
		t.Error("300 files count as all of them")
	}
}
