package gitlab

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// fakeGitLab serves the frozen fixtures as the poller's REST endpoints:
// pipelines list (+ per-pipeline detail), merged MRs (+ changes), commits.
func fakeGitLab(t *testing.T) *httptest.Server {
	t.Helper()
	read := func(dir, name string) json.RawMessage { return readFixture(t, dir, name) }
	serveRaw := func(body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
		}
	}

	// A two-item pipeline list; detail is served per id.
	pipelines, _ := json.Marshal([]json.RawMessage{
		read(apiDir, "pipeline_success.json"),
		read(apiDir, "pipeline_failed.json"),
	})
	mrs := read(apiDir, "merge_requests_merged.json")
	commits := read(apiDir, "commits.json")

	const enc = "migueljfsc%2Fwtc-demo-gitlab"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/"+enc+"/pipelines", serveRaw(pipelines))
	mux.HandleFunc("GET /api/v4/projects/"+enc+"/pipelines/2682902699", serveRaw(read(apiDir, "pipeline_success.json")))
	mux.HandleFunc("GET /api/v4/projects/"+enc+"/pipelines/2682903696", serveRaw(read(apiDir, "pipeline_failed.json")))
	mux.HandleFunc("GET /api/v4/projects/"+enc+"/merge_requests", serveRaw(mrs))
	mux.HandleFunc("GET /api/v4/projects/"+enc+"/merge_requests/1/changes", serveRaw(read(apiDir, "merge_request_changes.json")))
	mux.HandleFunc("GET /api/v4/projects/"+enc+"/repository/commits", serveRaw(commits))
	// Encoded path uses %2F; Go's mux decodes it, so also register decoded form.
	mux.HandleFunc("GET /api/v4/projects/migueljfsc/wtc-demo-gitlab/pipelines", serveRaw(pipelines))

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func newEngine(t *testing.T) *normalize.EngineHolder {
	t.Helper()
	e, err := normalize.NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	return normalize.NewEngineHolder(e)
}

// Two identical sweeps over the same fixtures must leave exactly one row per
// dedup key: the poller is the idempotent webhook-loss sweeper.
func TestPollerTwiceIsIdempotent(t *testing.T) {
	gl := fakeGitLab(t)
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	client := NewClient("t", gl.URL)
	p := NewPoller(client, st, newEngine(t), []string{testProject}, time.Minute, 0, "", slog.New(slog.NewTextHandler(nopWriter{}, nil)))

	ctx := context.Background()
	p.Sweep(ctx)
	after1 := len(listAll(t, st))
	p.Sweep(ctx)
	after2 := len(listAll(t, st))

	if after1 == 0 {
		t.Fatal("first sweep stored nothing")
	}
	if after1 != after2 {
		t.Errorf("row count changed across sweeps: %d → %d (not idempotent)", after1, after2)
	}
	// Expected distinct logical changes: 2 pipelines + 1 MR + commits.
	if after1 < 3 {
		t.Errorf("stored %d rows, expected at least 3 (2 pipelines + 1 MR)", after1)
	}
}

// The merged-MR row carries the enrichment payload (image bump) from the
// changes API — the tag↔revision link survives the full poller path.
func TestPollerEnrichesMR(t *testing.T) {
	gl := fakeGitLab(t)
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	p := NewPoller(NewClient("t", gl.URL), st, newEngine(t), []string{testProject}, time.Minute, 0, "", slog.New(slog.NewTextHandler(nopWriter{}, nil)))
	p.Sweep(context.Background())

	var found bool
	for _, ev := range listAll(t, st) {
		if ev.DedupKey == "gl:mr:migueljfsc/wtc-demo-gitlab:1:merged" {
			found = true
			if !strings.Contains(ev.Payload, "sha-190b65d7") {
				t.Errorf("MR payload missing image bump: %q", ev.Payload)
			}
		}
	}
	if !found {
		t.Fatal("merged MR row not found")
	}
}

// A pattern with a path needs the whole file, as it was at the end of the merge request.
func TestPollerReadsFilesWithAPath(t *testing.T) {
	gl := fakeGitLab(t)
	const file = "infrastructure%2Foverlays%2Fdev%2Fkustomization.yaml"
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v4/projects/migueljfsc%2Fwtc-demo-gitlab/repository/files/"+file+"/raw" {
			gl.Config.Handler.ServeHTTP(w, r)
			return
		}
		asked++
		if ref := r.URL.Query().Get("ref"); ref != "14f099315c8e1b58d1d634c80b905c3262f80cfb" {
			t.Errorf("ref = %s, want the head of the merge request", ref)
		}
		_, _ = w.Write([]byte("apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nnamespace: dev\nresources:\n" +
			"  - ../../base\nimages:\n  - name: registry.gitlab.com/migueljfsc/wtc-demo-gitlab\n    newTag: sha-190b65d7\n"))
	}))
	t.Cleanup(srv.Close)
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	images, err := enrich.NewPatterns([]enrich.ImagePattern{{
		Path: "images[name=*/{service}].newTag", Files: []string{"**/kustomization.yaml"}, Names: map[string]string{"wtc-demo-gitlab": "demo"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	p := NewPoller(NewClient("t", srv.URL), st, newEngine(t), []string{testProject}, time.Minute, 0, "", slog.New(slog.DiscardHandler))
	p.Images = enrich.NewPatternsHolder(images)
	p.Sweep(t.Context())
	p.Sweep(t.Context())
	found, _, err := st.ListEvents(t.Context(), store.Filter{Kinds: []string{string(model.KindMerge)}, Services: []string{"demo"}})
	if err != nil || len(found) != 1 || asked != 1 {
		t.Fatalf("%v %+v, read %d times", err, found, asked)
	}
	if want := `{"image_bumps":[{"file":"infrastructure/overlays/dev/kustomization.yaml","old":"sha-0000000","new":"sha-190b65d7","env":"","service":"demo"}]}`; found[0].Payload != want {
		t.Errorf("got  %s\nwant %s", found[0].Payload, want)
	}
}

// The list of commits names no files. Where nobody opened a merge request, nothing else
// tells them.
func TestPollerReadsTheFilesOfAPush(t *testing.T) {
	gl := fakeGitLab(t)
	var read []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		commit, isDiff := strings.CutSuffix(strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4/projects/migueljfsc%2Fwtc-demo-gitlab/repository/commits/"), "/diff")
		if !isDiff {
			gl.Config.Handler.ServeHTTP(w, r)
			return
		}
		read = append(read, commit[:7])
		_, _ = w.Write(readFixture(t, apiDir, "commit_diff.json"))
	}))
	t.Cleanup(srv.Close)
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	engine, err := normalize.NewEngine([]normalize.Rule{{Match: normalize.RuleMatch{Paths: []string{".gitmodules"}}, Set: normalize.RuleSet{Env: "dev"}}})
	if err != nil {
		t.Fatal(err)
	}
	p := NewPoller(NewClient("t", srv.URL), st, normalize.NewEngineHolder(engine), []string{testProject}, time.Minute, 0, "", slog.New(slog.DiscardHandler))
	p.Sweep(t.Context())
	p.Sweep(t.Context())
	// Not the merge of the merge request, nor the commit in it.
	if want := []string{"fc4f6eb", "c21a94b", "190b65d"}; !slices.Equal(read, want) {
		t.Errorf("read the files of %q, want %q", read, want)
	}
	found, _, err := st.ListEvents(t.Context(), store.Filter{Kinds: []string{string(model.KindPush)}, Envs: []string{"dev"}})
	if err != nil || len(found) != 3 {
		t.Errorf("%d commits in dev, %v", len(found), err)
	}
}

// A file that moved is gone from where it was.
func TestChangedNamesBothPlacesOfAMovedFile(t *testing.T) {
	files := changed([]diff{{NewPath: "prod/k.yaml", OldPath: "staging/k.yaml"}, {NewPath: "a", OldPath: "a"}})
	if len(files) != 3 || files[1].Name != "staging/k.yaml" {
		t.Errorf("%+v", files)
	}
}

func listAll(t *testing.T, st *store.Store) []model.Event {
	t.Helper()
	events, _, err := st.ListEvents(context.Background(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	return events
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }
