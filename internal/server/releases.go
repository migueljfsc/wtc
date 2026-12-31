package server

import (
	"context"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// releases are the git tags as they were when somebody last asked.
type releases struct {
	*normalize.Releases
	version int64
	rules   *normalize.Engine
}

// commits finds the commit of an image version, whether that holds it or is the name of a
// git tag.
func (s *Server) commits(ctx context.Context) *normalize.TagResolver {
	version, rules := s.store.GitTagsVersion(), s.engine.Load()
	known := s.releases.Load()
	if known == nil || known.version != version || known.rules != rules {
		tags, err := s.store.GitTags(ctx)
		if err != nil {
			s.log.Error("git tags", "error", err)
			return s.tags.Load()
		}
		known = &releases{version: version, rules: rules, Releases: normalize.NewReleases(tags, func(t model.GitTag) string {
			ev := model.Event{Source: t.Source, Kind: model.KindPush, Repo: t.Repo}
			_ = rules.Infer(&ev, normalize.Facts{Source: string(t.Source), Repo: t.Repo, Event: "push", PathsTruncated: true})
			return ev.Service
		})}
		s.releases.Store(known)
	}
	return s.tags.Load().With(known.Releases)
}

// saveTag is for the delivery of a git tag, which is no event.
func (s *Server) saveTag(ctx context.Context, tag model.GitTag, ok bool) {
	if !ok {
		return
	}
	if _, err := s.store.SaveGitTags(ctx, []model.GitTag{tag}); err != nil {
		s.log.Error("git tag", "repo", tag.Repo, "tag", tag.Name, "error", err)
	}
}
