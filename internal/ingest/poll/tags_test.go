package poll

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// An API without ETags, as that of GitLab.
func TestTagsLatestFirst(t *testing.T) {
	s := newSweeper(t)
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s.Store = st

	var tags []model.GitTag
	add := func(n int) {
		for range n {
			i := len(tags)
			tags = slices.Insert(tags, 0, model.GitTag{Source: model.SourceGitLab, Repo: "acme/api", Name: fmt.Sprintf("v0.%d.0", i), Commit: fmt.Sprintf("%040d", i)})
		}
	}
	add(2*PerPage + 10)

	broken := 0
	expect := func(what string, wantErr bool, wantTags int, want ...int) {
		t.Helper()
		var asked []int
		err := s.Tags(t.Context(), "acme/api", true, func(_ context.Context, page int, _ string) (TagPage, error) {
			asked = append(asked, page)
			if page == broken {
				return TagPage{}, errors.New("out of order")
			}
			from := min((page-1)*PerPage, len(tags))
			return TagPage{Tags: tags[from:min(from+PerPage, len(tags))]}, nil
		})
		stored, storeErr := st.GitTags(t.Context())
		if storeErr != nil {
			t.Fatal(storeErr)
		}
		if (err != nil) != wantErr || !slices.Equal(asked, want) || len(stored) != wantTags {
			t.Errorf("%s: asked for pages %v, want %v; %d tags, want %d; %v", what, asked, want, len(stored), wantTags, err)
		}
	}
	broken = 2
	expect("interrupted", true, PerPage, 1, 2)
	broken = 0
	expect("the first page is known, the others aren't", false, len(tags), 1, 2, 3)
	expect("nothing new", false, len(tags), 1)
	add(1)
	expect("a new one", false, len(tags), 1, 2)
}
