package store

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func seedCommits(t *testing.T, s *Store) time.Time {
	t.Helper()
	at := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	for i, c := range []struct {
		ref, repo string
		kind      model.Kind
	}{
		{strings.Repeat("a", 40), "acme/api", model.KindMerge},
		{strings.Repeat("a", 7), "acme/api", model.KindBuild},
		{strings.Repeat("a", 40), "acme/api", model.KindDeploy},
		{strings.Repeat("b", 40), "acme/web", model.KindMerge},
		{strings.Repeat("c", 40), "acme/api", model.KindMerge},
	} {
		e := testEvent("commit:"+string(rune('0'+i)), at.Add(time.Duration(i)*time.Hour), func(e *model.Event) {
			e.Ref, e.Repo, e.Kind, e.Facts = c.ref, c.repo, c.kind, `{"facts":{"paths":["main.go"]}}`
		})
		if _, _, err := s.Ingest(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	return at
}

func refs(events []model.Event) string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Ref[:1] + ":" + string(e.Kind)
	}
	return strings.Join(out, " ")
}

func TestEventsByShortRefs(t *testing.T) {
	s := openTestStore(t)
	seedCommits(t, s)
	kinds := []model.Kind{model.KindMerge, model.KindBuild}
	// More refs than fit in one statement, with the wanted ones in different ones.
	short := []string{"aaaaaaa"}
	for i := range 2 * shortRefBatch {
		short = append(short, fmt.Sprintf("%07d", i))
	}
	short = append(short, "bbbbbbb")
	got, err := s.EventsByShortRefs(t.Context(), short, kinds)
	if err != nil {
		t.Fatal(err)
	}
	if want := "a:merge a:build b:merge"; refs(got) != want {
		t.Errorf("got %q, want %q", refs(got), want)
	}
	if got, err = s.EventsByShortRefs(t.Context(), nil, kinds); err != nil || len(got) != 0 {
		t.Errorf("no refs: got %d events, err %v", len(got), err)
	}
}

func TestRepoEventsInWindow(t *testing.T) {
	s := openTestStore(t)
	at := seedCommits(t, s)
	got, err := s.RepoEventsInWindow(t.Context(), "acme/api", at.Add(time.Hour), at.Add(4*time.Hour),
		[]model.Kind{model.KindMerge, model.KindBuild})
	if err != nil {
		t.Fatal(err)
	}
	if want := "a:build c:merge"; refs(got) != want {
		t.Errorf("got %q, want %q", refs(got), want)
	}
	if got[0].Facts != "" || got[1].Facts == "" {
		t.Errorf("facts %q of the build and %q of the merge, want only the latter", got[0].Facts, got[1].Facts)
	}
}
