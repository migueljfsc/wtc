package store_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// Both reports say the same on every backend.
func TestPendingAndOverdue(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lite, err := store.Open(filepath.Join(t.TempDir(), "wtc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lite.Close() })
	tags, err := normalize.NewTagResolver(nil)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	sha := func(c string) string { return strings.Repeat(c, 40) }
	merge := func(number, c string) model.Event {
		return model.Event{Kind: model.KindMerge, Source: model.SourceGitHub, Repo: "acme/api", Ref: sha(c),
			Title: "PR #" + number + " merged: change " + c, URL: "https://github.com/acme/api/pull/" + number}
	}
	deploy := func(env, c string) model.Event {
		return model.Event{Kind: model.KindDeploy, Source: model.SourceFlux, Env: env, Service: "api",
			Artifact: "acme/api:sha-" + sha(c)[:7], Title: "deploy api"}
	}
	promote := merge("3", "e")
	promote.Env, promote.Service = "prod", "api"
	promote.Payload = `{"image_bumps":[{"new":"sha-` + sha("b")[:7] + `"}]}`
	stuck := deploy("staging", "c")
	stuck.Service, stuck.Status = "web", model.StatusStarted

	reports := func(st *store.Store) string {
		t.Helper()
		for i, e := range []model.Event{merge("1", "a"), deploy("prod", "a"), merge("2", "b"), deploy("staging", "b"), promote, stuck} {
			e.ID, e.DedupKey = "id-"+string(rune('a'+i)), "key-"+string(rune('a'+i))
			e.TS, e.IngestedAt = now.Add(time.Duration(i-12)*time.Hour), now
			if e.Status == "" {
				e.Status = model.StatusSucceeded
			}
			if _, _, err := st.Ingest(t.Context(), &e); err != nil {
				t.Fatal(err)
			}
		}
		pending, err := query.Pending(t.Context(), st, tags, query.PendingInput{From: "staging", To: "prod", Now: now})
		if err != nil {
			t.Fatal(err)
		}
		overdue, err := query.Overdue(t.Context(), st, tags, query.OverdueInput{Now: now, Previews: model.Previews{"pr-*"}})
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := pending.Total(); n != 1 || len(overdue.Items) != 2 {
			t.Errorf("%s: %d pending changes and %d overdue things, want 1 and 2", st.Backend(), n, len(overdue.Items))
		}
		out, err := json.MarshalIndent([]any{pending, overdue}, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if a, b := reports(lite), reports(st); a != b {
		t.Errorf("sqlite says\n%s\n%s says\n%s", a, st.Backend(), b)
	}
}
