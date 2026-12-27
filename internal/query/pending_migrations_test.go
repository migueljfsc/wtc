package query

import (
	"slices"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

func files(paths ...string) func(*model.Event) {
	return func(e *model.Event) {
		e.Facts = normalize.EncodeFactsRecord(normalize.Facts{Paths: paths}, nil)
	}
}

func cutFiles(paths ...string) func(*model.Event) {
	return func(e *model.Event) {
		e.Facts = normalize.EncodeFactsRecord(normalize.Facts{Paths: paths, PathsTruncated: true}, nil)
	}
}

func (h history) push(title, sha string, hours float64, muts ...func(*model.Event)) {
	h.put(title, hours, model.KindPush, func(e *model.Event) {
		e.Ref, e.Actor = sha40(sha), "carol"
		for _, m := range muts {
			m(e)
		}
	})
}

func migrations(s PendingService) map[string][]string {
	out := map[string][]string{}
	for _, c := range s.Changes {
		if len(c.Migrations) > 0 {
			out[c.Number] = c.Migrations
		}
	}
	return out
}

func TestPendingMarksMigrations(t *testing.T) {
	h := newHistory(t)
	h.pr("2", "in prod", "alice", "aaa1111", 80, files("migrations/0001_a.sql"))
	h.pr("3", "feat: orders", "bob", "bbb2222", 30, files("main.go", "migrations/0003_c.sql", "migrations/0002_b.up.sql", "migrations/0002_b.down.sql"))
	h.pr("4", "docs", "bob", "ccc3333", 28, files("README.md"))
	h.pr("5", "feat: users", "alice", "ddd4444", 20)                          // the webhook of a pull request names no files,
	h.push("feat: users (#5)", "ddd4444", 20, files("migrations/0004_d.sql")) // but that of the push does
	h.deploy("api", "prod", "aaa1111", 70)
	h.deploy("api", "staging", "ddd4444", 5)

	r := h.pending(store.AggScope{})
	s := r.Services[0]
	got := migrations(s)
	if len(got) != 2 || !slices.Equal(got["#3"], []string{"0002_b", "0003_c"}) || !slices.Equal(got["#5"], []string{"0004_d"}) {
		t.Errorf("migrations %v", got)
	}
	if s.WithMigrations != 2 || s.FilesUnknown != 0 || s.OtherCommits != 0 {
		t.Errorf("service = %+v", s)
	}
	if want := "staging to prod: 3 changes in 1 service, 2 with migrations"; r.Headline() != want {
		t.Errorf("headline %q, want %q", r.Headline(), want)
	}
	if r.Unchecked() != "" {
		t.Errorf("says %q, but all files are known", r.Unchecked())
	}
	for _, line := range []string{
		"feat: users (alice), **migration 0004\\_d**\n",
		"feat: orders (bob), **2 migrations, 0002\\_b to 0003\\_c**\n",
		"docs (bob)\n",
	} {
		if !strings.Contains(r.Markdown(), line) {
			t.Errorf("no %q in\n%s", line, r.Markdown())
		}
	}
}

func TestPendingSaysWhichFilesArentKnown(t *testing.T) {
	h := newHistory(t)
	h.pr("2", "in prod", "alice", "aaa1111", 80)
	h.pr("3", "too many files", "bob", "bbb2222", 30, cutFiles("a.go", "b.go"))
	h.pr("4", "too many files, but enough of them", "bob", "ccc3333", 28, cutFiles("migrations/0002_b.sql"))
	h.pr("5", "from a source without files", "bob", "ddd4444", 26)
	h.pr("6", "docs", "bob", "eee5555", 25, func(e *model.Event) { e.Payload = `{"files":["README.md"]}` }) // through /ingest/generic
	h.deploy("api", "prod", "aaa1111", 70)
	h.deploy("api", "staging", "eee5555", 5)

	r := h.pending(store.AggScope{})
	if s := r.Services[0]; s.FilesUnknown != 2 || s.WithMigrations != 1 {
		t.Errorf("%d unknown and %d with migrations, want 2 and 1", s.FilesUnknown, s.WithMigrations)
	}
	const want = "The files of 2 changes aren't known, so migrations in them aren't marked"
	if r.Unchecked() != want || !strings.HasSuffix(r.Markdown(), "\n"+want+".\n") {
		t.Errorf("says %q\n%s", r.Unchecked(), r.Markdown())
	}
	if want := "staging to prod: 4 changes in 1 service, 1 with a migration"; r.Headline() != want {
		t.Errorf("headline %q, want %q", r.Headline(), want)
	}
}

// A commit between pull requests is only counted, unless it brings a migration of its own.
func TestPendingListsAPushedMigration(t *testing.T) {
	h := newHistory(t)
	h.pr("2", "in prod", "alice", "aaa1111", 80)
	h.pr("3", "feat: orders", "bob", "bbb2222", 30, files("migrations/0002_b.sql"))
	h.push("part of #3", "bbb1111", 31, files("migrations/0002_b.sql"))
	h.push("fix: index", "ccc3333", 28, files("migrations/0003_c.sql"))
	h.push("typo", "ccc4444", 27, files("README.md"))
	h.push("unknown", "ccc5555", 26)
	h.pr("6", "docs", "bob", "eee5555", 25, files("README.md"))
	h.deploy("api", "prod", "aaa1111", 70)
	h.deploy("api", "staging", "eee5555", 5)

	s := h.only()
	if got := numbers(s); !slices.Equal(got, []string{"#6", "ccc3333", "#3"}) {
		t.Errorf("changes %v", got)
	}
	if s.OtherCommits != 3 || s.Total != 3 || s.WithMigrations != 2 || s.FilesUnknown != 0 {
		t.Errorf("service = %+v", s)
	}
}

func TestPendingBackLeavesMigrations(t *testing.T) {
	h := newHistory(t)
	h.pr("2", "in staging", "alice", "aaa1111", 80)
	h.pr("3", "feat: orders", "bob", "bbb2222", 30, files("migrations/0002_b.sql"))
	h.deploy("api", "staging", "aaa1111", 70)
	h.deploy("api", "prod", "bbb2222", 5)

	r := h.pending(store.AggScope{})
	want := "Goes back: staging runs an older version than prod, so this would undo these changes, but not the migrations that have run"
	if got := r.Remarks(r.Services[0]); !slices.Contains(got, want) {
		t.Errorf("remarks %q", got)
	}
}

func TestPendingTakesOwnMigrationFiles(t *testing.T) {
	h := newHistory(t)
	h.pr("2", "in prod", "alice", "aaa1111", 80)
	h.pr("3", "feat: orders", "bob", "bbb2222", 30, files("schema/orders.sql"))
	h.deploy("api", "prod", "aaa1111", 70)
	h.deploy("api", "staging", "bbb2222", 5)
	own, err := normalize.NewMigrationFiles([]string{"schema/**"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := Pending(t.Context(), h.st, resolver(t), PendingInput{From: "staging", To: "prod", Now: pnow, Migrations: own})
	if err != nil {
		t.Fatal(err)
	}
	if got := migrations(r.Services[0]); !slices.Equal(got["#3"], []string{"orders"}) {
		t.Errorf("migrations %v", got)
	}

	events, _, err := h.st.ListEvents(t.Context(), store.Filter{Kinds: []string{"deploy"}, Envs: []string{"staging"}})
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	h.deploy("api", "staging", "aaa1111", 60)
	about, err := AboutEvent(t.Context(), h.st, resolver(t), own, events[0])
	if err != nil || about.Brought == nil {
		t.Fatal(about, err)
	}
	if got := migrations(*about.Brought); !slices.Equal(got["#3"], []string{"orders"}) {
		t.Errorf("migrations of the deploy %v", got)
	}
}

func TestPendingChangeAside(t *testing.T) {
	for _, tt := range []struct {
		c    PendingChange
		want string
	}{
		{PendingChange{}, ""},
		{PendingChange{Unsure: true}, "may not affect api"},
		{PendingChange{Migrations: []string{"1_a"}}, "migration 1_a"},
		{PendingChange{Migrations: []string{"1_a", "2_b", "3_c"}, Unsure: true}, "3 migrations, 1_a to 3_c, may not affect api"},
	} {
		if got := tt.c.Aside("api"); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}
