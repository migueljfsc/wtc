package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/ingest/poll"
)

// errNotFound marks an HTTP 404 so ListNamespaceProjects can fall back from
// the group endpoint to the user endpoint (user namespaces are not groups).
var errNotFound = errors.New("not found")

const defaultBase = "https://gitlab.com"

// Client is a minimal hand-rolled GitLab REST (v4) client. A handful of
// endpoints, one token — a full SDK dependency isn't justified. Mirrors
// internal/ingest/github.Client.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// NewClient builds a client; base overrides the instance root for
// self-managed GitLab and tests ("" = gitlab.com). The token is sent as
// PRIVATE-TOKEN (personal/project/group access token).
func NewClient(token, base string) *Client {
	if base == "" {
		base = defaultBase
	}
	return &Client{
		base:  strings.TrimRight(base, "/"),
		token: token,
		http:  &http.Client{Timeout: 30 * time.Second},
	}
}

// encodeProject URL-encodes a project path ("group/service") for use as a
// path segment — GitLab addresses projects by id or by the "/"→"%2F" encoded
// path. Project paths contain no other reserved characters.
func encodeProject(path string) string {
	return strings.ReplaceAll(path, "/", "%2F")
}

// get performs one authenticated GET and returns the raw body. Callers decode;
// capture mode wants the untouched bytes.
func (c *Client) get(ctx context.Context, path string, params url.Values) ([]byte, error) {
	u := c.base + "/api/v4" + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("PRIVATE-TOKEN", c.token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gitlab api %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return nil, fmt.Errorf("gitlab api %s: read body: %w", path, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("gitlab api %s: HTTP 404: %w", path, errNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gitlab api %s: HTTP %d: %s", path, resp.StatusCode, poll.ErrorText(body))
	}
	return body, nil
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
	if errors.Is(err, errNotFound) {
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

// mrChanges is GET /projects/:id/merge_requests/:iid/changes — shape verified
// against testdata/gitlab/api/merge_request_changes.json.
type mrChanges struct {
	Changes []struct {
		NewPath string `json:"new_path"`
		OldPath string `json:"old_path"`
		Diff    string `json:"diff"` // unified diff for this file, no +++/--- headers
	} `json:"changes"`
	Overflow bool `json:"overflow"` // GitLab truncated the change set
}

func (m mrChanges) files() []enrich.File {
	files := make([]enrich.File, 0, len(m.Changes))
	for _, ch := range m.Changes {
		files = append(files, enrich.File{Name: ch.NewPath, Diff: ch.Diff})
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
	return mc.files(), mc.Overflow, nil
}

// File returns a file as it is in a commit.
func (c *Client) File(ctx context.Context, project, commit, file string) ([]byte, error) {
	path := fmt.Sprintf("/projects/%s/repository/files/%s/raw", encodeProject(project), url.PathEscape(file))
	return c.get(ctx, path, url.Values{"ref": {commit}})
}

func pageParams(page int) url.Values {
	return url.Values{"per_page": {strconv.Itoa(poll.PerPage)}, "page": {strconv.Itoa(page)}}
}
