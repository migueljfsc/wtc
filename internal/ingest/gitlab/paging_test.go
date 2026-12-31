package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// The watermark moves to the newest item, so whatever a sweep doesn't read on
// later pages is never asked for again.
func TestPollerReadsEveryPage(t *testing.T) {
	now := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	at := func(i int) string { return now.Add(-time.Duration(i) * time.Minute).Format(time.RFC3339) }
	var pipelines, mrs, commits, tags []map[string]any
	for i := range 130 {
		pipelines = append(pipelines, map[string]any{"id": i + 1, "status": "success", "created_at": at(i), "updated_at": at(i)})
		mrs = append(mrs, map[string]any{"iid": i + 1, "title": "t", "state": "merged", "merged_at": at(i)})
		commits = append(commits, map[string]any{"id": fmt.Sprintf("%040d", i), "title": "t", "committed_date": at(i)})
		tags = append(tags, map[string]any{"name": fmt.Sprintf("v1.%d.0", 200-i), "commit": map[string]any{"id": fmt.Sprintf("%040d", i)}})
	}
	list := func(items []map[string]any) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			from := min(max(page-1, 0)*size, len(items))
			_ = json.NewEncoder(w).Encode(items[from:min(from+size, len(items))])
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v4/projects/{project}/pipelines", list(pipelines))
	mux.HandleFunc("GET /api/v4/projects/{project}/pipelines/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(r.PathValue("id"))
		_ = json.NewEncoder(w).Encode(pipelines[id-1])
	})
	mux.HandleFunc("GET /api/v4/projects/{project}/merge_requests", list(mrs))
	mux.HandleFunc("GET /api/v4/projects/{project}/merge_requests/{iid}/changes", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"changes":[]}`))
	})
	mux.HandleFunc("GET /api/v4/projects/{project}/repository/commits", list(commits))
	pages := 0
	mux.HandleFunc("GET /api/v4/projects/{project}/repository/tags", func(w http.ResponseWriter, r *http.Request) {
		pages++
		list(tags)(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	p := NewPoller(NewClient("t", srv.URL), st, newEngine(t), []string{"acme/api"}, time.Minute, 0, "", slog.New(slog.DiscardHandler))
	p.Sweep(context.Background())

	for _, kind := range []model.Kind{model.KindBuild, model.KindMerge, model.KindPush} {
		evs, err := st.EventsInWindow(context.Background(), time.Time{}, time.Now(), []model.Kind{kind})
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) != 130 {
			t.Errorf("%s: stored %d, want 130", kind, len(evs))
		}
	}
	known := func() int {
		all, err := st.GitTags(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	if n := known(); n != 130 || pages != 2 {
		t.Errorf("%d tags from %d pages, want 130 from 2", n, pages)
	}

	// The latest come first, so one page tells that there is no other.
	tags, pages = append([]map[string]any{{"name": "v2.0.0", "commit": map[string]any{"id": fmt.Sprintf("%040d", 7)}}}, tags...), 0
	p.Sweep(context.Background())
	p.Sweep(context.Background())
	if n := known(); n != 131 || pages != 3 {
		t.Errorf("%d tags from %d more pages, want 131 from 3", n, pages)
	}
}
