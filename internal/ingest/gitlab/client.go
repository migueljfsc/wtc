package gitlab

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/ingest/poll"
	"github.com/migueljfsc/wtc/internal/model"
)

const defaultBase = "https://gitlab.com"

// Client reads the few endpoints of GitLab's REST API (v4) that the poller needs.
type Client struct{ api *poll.API }

// NewClient builds a client; base overrides the instance root for
// self-managed GitLab and tests ("" = gitlab.com). The token is sent as
// PRIVATE-TOKEN (personal/project/group access token).
func NewClient(token, base string) *Client {
	header := http.Header{"Accept": {"application/json"}}
	if token != "" {
		header.Set("PRIVATE-TOKEN", token)
	}
	return &Client{poll.NewAPI(string(model.SourceGitLab), strings.TrimRight(cmp.Or(base, defaultBase), "/")+"/api/v4", header)}
}

// encodeProject URL-encodes a project path ("group/service") for use as a
// path segment — GitLab addresses projects by id or by the "/"→"%2F" encoded
// path. Project paths contain no other reserved characters.
func encodeProject(path string) string {
	return strings.ReplaceAll(path, "/", "%2F")
}

func (c *Client) get(ctx context.Context, path string, params url.Values) ([]byte, error) {
	a, err := c.api.Get(ctx, path, params, nil) // GitLab counts unchanged answers as well
	return a.Body, err
}

// parseProjectPaths extracts non-archived project paths from one page of a
// group/user project listing (fixture: testdata/gitlab/api/
// namespace_projects.json). total is the RAW page size — pagination must stop
// on it, not on the filtered count.
func parseProjectPaths(body []byte) (paths []string, total int, err error) {
	var batch []struct {
		PathWithNamespace string `json:"path_with_namespace"`
		Archived          bool   `json:"archived"`
	}
	if err := json.Unmarshal(body, &batch); err != nil {
		return nil, 0, fmt.Errorf("decode project list: %w", err)
	}
	paths = make([]string, 0, len(batch))
	for _, p := range batch {
		if p.PathWithNamespace != "" && !p.Archived {
			paths = append(paths, p.PathWithNamespace)
		}
	}
	return paths, len(batch), nil
}

// ListNamespaceProjects lists project paths under a namespace, for glob scope
// resolution. A namespace may be a group (subgroups included — `**`
// patterns reach them) or a user; GitLab serves them on different endpoints,
// so a group 404 falls back to the user endpoint. Pages like the github
// discovery.
func (c *Client) ListNamespaceProjects(ctx context.Context, namespace string) ([]string, error) {
	paths, err := c.listProjects(ctx, "/groups/"+encodeProject(namespace)+"/projects",
		url.Values{"include_subgroups": {"true"}})
	if poll.NotFound(err) {
		return c.listProjects(ctx, "/users/"+url.PathEscape(namespace)+"/projects", nil)
	}
	return paths, err
}

func (c *Client) listProjects(ctx context.Context, path string, extra url.Values) ([]string, error) {
	var all []string
	for page := 1; ; page++ {
		params := pageParams(page)
		params.Set("archived", "false")
		params.Set("order_by", "path")
		params.Set("sort", "asc")
		for k, v := range extra {
			params[k] = v
		}
		body, err := c.get(ctx, path, params)
		if err != nil {
			return nil, err
		}
		paths, total, err := parseProjectPaths(body)
		if err != nil {
			return nil, fmt.Errorf("gitlab api %s: %w", path, err)
		}
		all = append(all, paths...)
		if total < poll.PerPage {
			return all, nil
		}
	}
}

// The three poller resources (SPEC §7 analog).

// ListPipelines returns raw JSON of one page of the pipelines updated at/after
// since, oldest first. The list items are sparse — the poller fetches
// per-pipeline detail for finished_at/duration/actor.
func (c *Client) ListPipelines(ctx context.Context, project string, since time.Time, page int) ([]byte, error) {
	params := pageParams(page)
	params.Set("updated_after", since.UTC().Format(time.RFC3339))
	params.Set("order_by", "updated_at")
	params.Set("sort", "asc")
	return c.get(ctx, "/projects/"+encodeProject(project)+"/pipelines", params)
}

// GetPipeline returns raw JSON of a single pipeline (the rich object:
// finished_at, duration, user).
func (c *Client) GetPipeline(ctx context.Context, project string, id int64) ([]byte, error) {
	return c.get(ctx, fmt.Sprintf("/projects/%s/pipelines/%d", encodeProject(project), id), nil)
}

// ListMergedMRs returns raw JSON of one page of the merged MRs updated at/after
// since. GitLab supports state=merged server-side (unlike GitHub's
// closed-then-filter).
func (c *Client) ListMergedMRs(ctx context.Context, project string, since time.Time, page int) ([]byte, error) {
	params := pageParams(page)
	params.Set("state", "merged")
	params.Set("updated_after", since.UTC().Format(time.RFC3339))
	params.Set("order_by", "updated_at")
	params.Set("sort", "asc")
	return c.get(ctx, "/projects/"+encodeProject(project)+"/merge_requests", params)
}

// ListCommits returns raw JSON of one page of the default-branch commits since
// the given time (no ref_name ⇒ the project's default branch).
func (c *Client) ListCommits(ctx context.Context, project string, since time.Time, page int) ([]byte, error) {
	params := pageParams(page)
	params.Set("since", since.UTC().Format(time.RFC3339))
	return c.get(ctx, "/projects/"+encodeProject(project)+"/repository/commits", params)
}

// ListTags returns raw JSON of one page of the git tags, latest first.
func (c *Client) ListTags(ctx context.Context, project string, page int) ([]byte, error) {
	params := pageParams(page)
	params.Set("order_by", "updated")
	params.Set("sort", "desc")
	return c.get(ctx, "/projects/"+encodeProject(project)+"/repository/tags", params)
}

// mrChanges is GET /projects/:id/merge_requests/:iid/changes — shape verified
// against testdata/gitlab/api/merge_request_changes.json.
type mrChanges struct {
	Changes  []diff `json:"changes"`
	Overflow bool   `json:"overflow"` // GitLab truncated the change set
}

// diff is what a merge request or commit did to a file, see also
// testdata/gitlab/api/commit_diff.json.
type diff struct {
	NewPath string `json:"new_path"`
	OldPath string `json:"old_path"`
	Diff    string `json:"diff"` // unified diff for this file, no +++/--- headers
}

func changed(diffs []diff) []enrich.File {
	files := make([]enrich.File, 0, len(diffs))
	for _, d := range diffs {
		files = append(files, enrich.File{Name: d.NewPath, Diff: d.Diff})
		if d.OldPath != "" && d.OldPath != d.NewPath {
			files = append(files, enrich.File{Name: d.OldPath}) // it's gone from there
		}
	}
	return files
}

// ListMRFiles returns an MR's changed files; truncated reports that GitLab cut
// the list short.
func (c *Client) ListMRFiles(ctx context.Context, project string, iid int) (files []enrich.File, truncated bool, err error) {
	raw, err := c.get(ctx, fmt.Sprintf("/projects/%s/merge_requests/%d/changes", encodeProject(project), iid), nil)
	if err != nil {
		return nil, false, err
	}
	var mc mrChanges
	if err := json.Unmarshal(raw, &mc); err != nil {
		return nil, false, fmt.Errorf("decode mr changes: %w", err)
	}
	return changed(mc.Changes), mc.Overflow, nil
}

// CommitChange returns what a commit did to files. That of a merge is compared with its
// first parent.
func (c *Client) CommitChange(ctx context.Context, project, sha string) (enrich.Change, error) {
	raw, err := c.get(ctx, "/projects/"+encodeProject(project)+"/repository/commits/"+sha+"/diff", pageParams(1))
	if err != nil {
		return enrich.Change{}, err
	}
	var diffs []diff
	if err := json.Unmarshal(raw, &diffs); err != nil {
		return enrich.Change{}, fmt.Errorf("decode commit diff: %w", err)
	}
	return enrich.Change{Files: changed(diffs), Truncated: len(diffs) >= poll.PerPage, Read: func(file string) ([]byte, error) {
		return c.File(ctx, project, sha, file)
	}}, nil
}

// File returns a file as it is in a commit.
func (c *Client) File(ctx context.Context, project, commit, file string) ([]byte, error) {
	path := fmt.Sprintf("/projects/%s/repository/files/%s/raw", encodeProject(project), url.PathEscape(file))
	return c.get(ctx, path, url.Values{"ref": {commit}})
}

func pageParams(page int) url.Values {
	return url.Values{"per_page": {strconv.Itoa(poll.PerPage)}, "page": {strconv.Itoa(page)}}
}
