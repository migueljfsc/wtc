package store

import (
	"slices"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestGitTags(t *testing.T) {
	s := openTestStore(t)
	save := func(news bool, repo string, tags ...model.GitTag) {
		t.Helper()
		for i := range tags {
			tags[i].Source, tags[i].Repo = model.SourceGitHub, repo
		}
		got, err := s.SaveGitTags(t.Context(), tags)
		if err != nil {
			t.Fatal(err)
		}
		if got != news {
			t.Errorf("saving %v: news = %v, want %v", tags, got, news)
		}
	}
	one, two := model.GitTag{Name: "v1.0.0", Commit: "aaa1111"}, model.GitTag{Name: "v1.1.0", Commit: "bbb2222"}
	before := s.GitTagsVersion()
	save(true, "acme/api", one, two)
	save(true, "acme/web", one)
	save(false, "acme/web")
	version := s.GitTagsVersion()
	if version == before {
		t.Error("nobody would notice the new tags")
	}
	save(false, "acme/api", two)
	if s.GitTagsVersion() != version {
		t.Error("known tags count as new")
	}
	save(true, "acme/api", model.GitTag{Name: "v1.1.0", Commit: "ccc3333"}) // it was moved
	if s.GitTagsVersion() == version {
		t.Error("nobody would notice the moved tag")
	}

	all, err := s.GitTags(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []model.GitTag{
		{Source: model.SourceGitHub, Repo: "acme/api", Name: "v1.0.0", Commit: "aaa1111"},
		{Source: model.SourceGitHub, Repo: "acme/api", Name: "v1.1.0", Commit: "ccc3333"},
		{Source: model.SourceGitHub, Repo: "acme/web", Name: "v1.0.0", Commit: "aaa1111"},
	}
	if !slices.Equal(all, want) {
		t.Errorf("got %v, want %v", all, want)
	}
}
