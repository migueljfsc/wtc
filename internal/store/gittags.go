package store

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
)

const gitTagColumns = `source, repo, name, commit_sha`

// GitTags returns all that are known, by repo and name.
func (s *Store) GitTags(ctx context.Context) ([]model.GitTag, error) {
	return s.gitTags(ctx, s.readDB, "")
}

func (s *Store) gitTags(ctx context.Context, db *dbConn, where string, args ...any) ([]model.GitTag, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+gitTagColumns+` FROM git_tags`+where+` ORDER BY repo, name`, args...)
	if err != nil {
		return nil, fmt.Errorf("read git tags: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []model.GitTag
	for rows.Next() {
		var t model.GitTag
		if err := rows.Scan(&t.Source, &t.Repo, &t.Name, &t.Commit); err != nil {
			return nil, fmt.Errorf("scan git tag: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveGitTags remembers the tags, all of one repo, and reports whether any was new or
// moved. One that was deleted stays: what was built from it still runs.
func (s *Store) SaveGitTags(ctx context.Context, tags []model.GitTag) (news bool, err error) {
	if len(tags) == 0 {
		return false, nil
	}
	known, err := s.gitTags(ctx, s.writeDB, ` WHERE repo = ?`, tags[0].Repo)
	if err != nil {
		return false, err
	}
	at := make(map[string]string, len(known))
	for _, t := range known {
		at[t.Name] = t.Commit
	}
	tags = slices.DeleteFunc(slices.Clone(tags), func(t model.GitTag) bool { return at[t.Name] == t.Commit })
	for batch := range slices.Chunk(tags, shortRefBatch) {
		args := make([]any, 0, 4*len(batch))
		for _, t := range batch {
			args = append(args, t.Source, t.Repo, t.Name, t.Commit)
		}
		if _, err := s.writeDB.ExecContext(ctx,
			`INSERT INTO git_tags (`+gitTagColumns+`) VALUES `+strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?), ", len(batch)), ", ")+
				s.dialect.orUpdate("repo, name", "", replace("commit_sha")), args...); err != nil {
			return false, fmt.Errorf("save git tags of %s: %w", tags[0].Repo, err)
		}
		s.gitTagsVersion.Add(1)
	}
	return len(tags) > 0, nil
}

// GitTagsVersion changes with every change to the git tags.
func (s *Store) GitTagsVersion() int64 { return s.gitTagsVersion.Load() }
