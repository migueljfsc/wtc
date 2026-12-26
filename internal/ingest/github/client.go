// Package github implements the GitHub ingest paths: the API poller (primary
// for private deployments) and, together with internal/server, the webhook
// normalizers. Parsers are written against captured fixtures only.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/ingest/poll"
)

const apiBase = "https://api.github.com"

// errNotFound marks an HTTP 404: the item was deleted, or the token can't see it.
var errNotFound = errors.New("not found")

// Client is a minimal hand-rolled GitHub REST client. A handful of
// endpoints, one token — a full SDK dependency isn't justified.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// NewClient builds a client; base overrides the API root for tests ("" =
// api.github.com).
func NewClient(token, base string) *Client {
	if base == "" {
		base = apiBase
	}
	return &Client{
		base:  base,
		token: token,
		http:  &http.Client{Timeout: 30 * time.Second},
	}
}

// Get performs one authenticated GET and returns the raw body. Callers
// decode; capture mode wants the untouched bytes.
func (c *Client) Get(ctx context.Context, path string, params url.Values) ([]byte, error) {
	return c.get(ctx, "application/vnd.github+json", path, params)
}

func (c *Client) get(ctx context.Context, accept, path string, params url.Values) ([]byte, error) {
	u := c.base + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github api %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return nil, fmt.Errorf("github api %s: read body: %w", path, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("github api %s: HTTP 404: %w", path, errNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github api %s: HTTP %d: %s", path, resp.StatusCode, poll.ErrorText(body))
	}
	return body, nil
}

// The three poller resources (SPEC §7). Every list is newest first.

const createdFmt = "2006-01-02T15:04:05Z"

// ListWorkflowRuns returns raw JSON of one page of the workflow runs created
// between since and until; a zero until means no end.
func (c *Client) ListWorkflowRuns(ctx context.Context, repo string, since, until time.Time, page int) ([]byte, error) {
	created := ">=" + since.UTC().Format(createdFmt)
	if !until.IsZero() {
		created = since.UTC().Format(createdFmt) + ".." + until.UTC().Format(createdFmt)
	}
	params := pageParams(page)
	params.Set("created", created)
	return c.Get(ctx, "/repos/"+repo+"/actions/runs", params)
}

// GetWorkflowRunAttempt returns raw JSON of one attempt of a workflow run.
func (c *Client) GetWorkflowRunAttempt(ctx context.Context, repo string, id int64, attempt int) ([]byte, error) {
	return c.Get(ctx, fmt.Sprintf("/repos/%s/actions/runs/%d/attempts/%d", repo, id, attempt), nil)
}

// ListClosedPRs returns raw JSON of one page of the closed PRs, last updated
// first. GitHub can filter neither by date nor by merged.
func (c *Client) ListClosedPRs(ctx context.Context, repo string, page int) ([]byte, error) {
	params := pageParams(page)
	params.Set("state", "closed")
	params.Set("sort", "updated")
	params.Set("direction", "desc")
	return c.Get(ctx, "/repos/"+repo+"/pulls", params)
}

// ListCommits returns raw JSON of one page of the default-branch commits since
// the given time.
func (c *Client) ListCommits(ctx context.Context, repo string, since time.Time, page int) ([]byte, error) {
	params := pageParams(page)
	params.Set("since", since.UTC().Format(time.RFC3339))
	return c.Get(ctx, "/repos/"+repo+"/commits", params)
}

// prFile is one item of GET /repos/{repo}/pulls/{n}/files — shape verified
// against testdata/github/rest/pull_request_files.json.
type prFile struct {
	Filename string `json:"filename"`
	Status   string `json:"status"`
	Patch    string `json:"patch"` // absent for binary/huge files
}

// ListPRFiles fetches one page of a merged PR's changed files. truncated
// reports a full page — callers must treat the path list as incomplete,
// exactly like GitHub's own push-payload cap.
func (c *Client) ListPRFiles(ctx context.Context, repo string, number int) (files []enrich.File, truncated bool, err error) {
	raw, err := c.Get(ctx, fmt.Sprintf("/repos/%s/pulls/%d/files", repo, number), pageParams(1))
	if err != nil {
		return nil, false, err
	}
	var list []prFile
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, false, fmt.Errorf("decode pr files: %w", err)
	}
	for _, f := range list {
		files = append(files, enrich.File{Name: f.Filename, Diff: f.Patch})
	}
	return files, len(list) >= poll.PerPage, nil
}

// File returns a file as it is in a commit.
func (c *Client) File(ctx context.Context, repo, commit, file string) ([]byte, error) {
	path := (&url.URL{Path: "/repos/" + repo + "/contents/" + file}).EscapedPath()
	return c.get(ctx, "application/vnd.github.raw+json", path, url.Values{"ref": {commit}})
}

func pageParams(page int) url.Values {
	return url.Values{"per_page": {strconv.Itoa(poll.PerPage)}, "page": {strconv.Itoa(page)}}
}

// ListAccessibleRepos returns every non-archived repo the token can see
// (owner + collaborator + org member), as "owner/name". Used when
// sources.github.repos is left empty ("watch everything the token can see").
// Pages via ?page= since Get doesn't surface Link headers.
func (c *Client) ListAccessibleRepos(ctx context.Context) ([]string, error) {
	var repos []string
	for page := 1; ; page++ {
		params := pageParams(page)
		params.Set("affiliation", "owner,collaborator,organization_member")
		params.Set("sort", "full_name")
		body, err := c.Get(ctx, "/user/repos", params)
		if err != nil {
			return nil, fmt.Errorf("list accessible repos: %w", err)
		}
		var batch []struct {
			FullName string `json:"full_name"`
			Archived bool   `json:"archived"`
		}
		if err := json.Unmarshal(body, &batch); err != nil {
			return nil, fmt.Errorf("list accessible repos: decode: %w", err)
		}
		for _, r := range batch {
			if r.FullName != "" && !r.Archived {
				repos = append(repos, r.FullName)
			}
		}
		if len(batch) < poll.PerPage {
			return repos, nil
		}
	}
}
