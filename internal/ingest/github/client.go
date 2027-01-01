// Package github implements the GitHub ingest paths: the API poller (primary
// for private deployments) and, together with internal/server, the webhook
// normalizers. Parsers are written against captured fixtures only.
package github

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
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

const apiBase = "https://api.github.com"

// APIAddress is where the API of a GitHub instance is, given where people open it: "" for
// github.com, a server of one's own, or a subdomain of ghe.com. It takes the address of
// the API itself, too.
func APIAddress(base string) string {
	base = strings.TrimRight(base, "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return apiBase
	}
	switch host := u.Hostname(); {
	case host == "github.com" || host == "www.github.com":
		return apiBase
	case base == apiBase, strings.HasSuffix(u.Path, "/api/v3"), strings.HasPrefix(host, "api.") && strings.HasSuffix(host, ".ghe.com"):
		return base
	case strings.HasSuffix(host, ".ghe.com"):
		return "https://api." + host
	}
	return base + "/api/v3"
}

// Client reads the few endpoints of GitHub's REST API that the poller needs.
type Client struct{ api *poll.API }

// NewClient builds a client; base is the address of the API ("" = api.github.com), see
// APIAddress.
func NewClient(token, base string) *Client {
	header := http.Header{"Accept": {"application/vnd.github+json"}, "X-Github-Api-Version": {"2022-11-28"}}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	return &Client{poll.NewAPI(string(model.SourceGitHub), cmp.Or(base, apiBase), header)}
}

// The three poller resources (SPEC §7). Every list is newest first. etag is the one of
// an answer that is known already, or "".

const createdFmt = "2006-01-02T15:04:05Z"

// ListWorkflowRuns returns raw JSON of one page of the workflow runs created
// between since and until; a zero until means no end.
func (c *Client) ListWorkflowRuns(ctx context.Context, repo string, since, until time.Time, page int, etag string) (poll.Answer, error) {
	created := ">=" + since.UTC().Format(createdFmt)
	if !until.IsZero() {
		created = since.UTC().Format(createdFmt) + ".." + until.UTC().Format(createdFmt)
	}
	params := pageParams(page)
	params.Set("created", created)
	return c.api.Get(ctx, "/repos/"+repo+"/actions/runs", params, poll.IfChanged(etag))
}

// GetWorkflowRunAttempt returns raw JSON of one attempt of a workflow run.
func (c *Client) GetWorkflowRunAttempt(ctx context.Context, repo string, id int64, attempt int, etag string) (poll.Answer, error) {
	return c.api.Get(ctx, fmt.Sprintf("/repos/%s/actions/runs/%d/attempts/%d", repo, id, attempt), nil, poll.IfChanged(etag))
}

// GetWorkflowRun returns raw JSON of a workflow run.
func (c *Client) GetWorkflowRun(ctx context.Context, repo, id string) (poll.Answer, error) {
	return c.api.Get(ctx, "/repos/"+repo+"/actions/runs/"+id, nil, nil)
}

// ListDeployments returns raw JSON of one page of the deployments, last created first.
// GitHub can't filter them by date.
func (c *Client) ListDeployments(ctx context.Context, repo string, page int, etag string) (poll.Answer, error) {
	return c.api.Get(ctx, "/repos/"+repo+"/deployments", pageParams(page), poll.IfChanged(etag))
}

// GetDeployment returns raw JSON of a deployment.
func (c *Client) GetDeployment(ctx context.Context, repo string, id int64) (poll.Answer, error) {
	return c.api.Get(ctx, fmt.Sprintf("/repos/%s/deployments/%d", repo, id), nil, nil)
}

// ListDeploymentStatuses returns raw JSON of what happened to a deployment, newest first.
func (c *Client) ListDeploymentStatuses(ctx context.Context, repo string, id int64, etag string) (poll.Answer, error) {
	return c.api.Get(ctx, fmt.Sprintf("/repos/%s/deployments/%d/statuses", repo, id), pageParams(1), poll.IfChanged(etag))
}

// ListClosedPRs returns raw JSON of one page of the closed PRs, last updated
// first. GitHub can filter neither by date nor by merged.
func (c *Client) ListClosedPRs(ctx context.Context, repo string, page int, etag string) (poll.Answer, error) {
	params := pageParams(page)
	params.Set("state", "closed")
	params.Set("sort", "updated")
	params.Set("direction", "desc")
	return c.api.Get(ctx, "/repos/"+repo+"/pulls", params, poll.IfChanged(etag))
}

// ListCommits returns raw JSON of one page of the default-branch commits since
// the given time.
func (c *Client) ListCommits(ctx context.Context, repo string, since time.Time, page int, etag string) (poll.Answer, error) {
	params := pageParams(page)
	params.Set("since", since.UTC().Format(time.RFC3339))
	a, err := c.api.Get(ctx, "/repos/"+repo+"/commits", params, poll.IfChanged(etag))
	var e *poll.StatusError
	if errors.As(err, &e) && e.Code == http.StatusConflict && strings.Contains(e.Error(), "Repository is empty") {
		return poll.Answer{Body: []byte("[]")}, nil // nobody has pushed to it yet
	}
	return a, err
}

// ListTags returns raw JSON of one page of the git tags, sorted by name.
func (c *Client) ListTags(ctx context.Context, repo string, page int, etag string) (poll.Answer, error) {
	return c.api.Get(ctx, "/repos/"+repo+"/tags", pageParams(page), poll.IfChanged(etag))
}

// prFile is one item of GET /repos/{repo}/pulls/{n}/files — shape verified
// against testdata/github/rest/pull_request_files.json.
type prFile struct {
	Filename string `json:"filename"`
	Previous string `json:"previous_filename"` // of one that was renamed
	Status   string `json:"status"`
	Patch    string `json:"patch"` // absent for binary/huge files
}

func changed(list []prFile) []enrich.File {
	var files []enrich.File
	for _, f := range list {
		files = append(files, enrich.File{Name: f.Filename, Diff: f.Patch})
		if f.Previous != "" {
			files = append(files, enrich.File{Name: f.Previous}) // it's gone from there
		}
	}
	return files
}

// ListPRFiles fetches one page of a merged PR's changed files. truncated
// reports a full page — callers must treat the path list as incomplete,
// exactly like GitHub's own push-payload cap.
func (c *Client) ListPRFiles(ctx context.Context, repo string, number int) (files []enrich.File, truncated bool, err error) {
	a, err := c.api.Get(ctx, fmt.Sprintf("/repos/%s/pulls/%d/files", repo, number), pageParams(1), nil)
	if err != nil {
		return nil, false, err
	}
	var list []prFile
	if err := json.Unmarshal(a.Body, &list); err != nil {
		return nil, false, fmt.Errorf("decode pr files: %w", err)
	}
	return changed(list), len(list) >= poll.PerPage, nil
}

// maxCommitFiles is how many files GitHub lists with a commit.
const maxCommitFiles = 300

// CommitChange returns what a commit did to files. That of a merge is compared with its
// first parent.
func (c *Client) CommitChange(ctx context.Context, repo, sha string) (enrich.Change, error) {
	a, err := c.api.Get(ctx, "/repos/"+repo+"/commits/"+sha, nil, nil)
	if err != nil {
		return enrich.Change{}, err
	}
	change, err := commitChange(a.Body)
	change.Read = func(file string) ([]byte, error) { return c.File(ctx, repo, sha, file) }
	return change, err
}

func commitChange(raw []byte) (enrich.Change, error) {
	var commit struct {
		Files []prFile `json:"files"`
	}
	if err := json.Unmarshal(raw, &commit); err != nil {
		return enrich.Change{}, fmt.Errorf("decode commit files: %w", err)
	}
	return enrich.Change{Files: changed(commit.Files), Truncated: len(commit.Files) >= maxCommitFiles}, nil
}

// File returns a file as it is in a commit.
func (c *Client) File(ctx context.Context, repo, commit, file string) ([]byte, error) {
	path := (&url.URL{Path: "/repos/" + repo + "/contents/" + file}).EscapedPath()
	a, err := c.api.Get(ctx, path, url.Values{"ref": {commit}}, http.Header{"Accept": {"application/vnd.github.raw+json"}})
	return a.Body, err
}

func pageParams(page int) url.Values {
	return url.Values{"per_page": {strconv.Itoa(poll.PerPage)}, "page": {strconv.Itoa(page)}}
}

// ListAccessibleRepos returns every non-archived repo the token can see
// (owner + collaborator + org member), as "owner/name". Used when
// sources.github.repos is left empty ("watch everything the token can see").
func (c *Client) ListAccessibleRepos(ctx context.Context) ([]string, error) {
	var repos []string
	for page := 1; ; page++ {
		params := pageParams(page)
		params.Set("affiliation", "owner,collaborator,organization_member")
		params.Set("sort", "full_name")
		a, err := c.api.Get(ctx, "/user/repos", params, nil)
		if err != nil {
			return nil, fmt.Errorf("list accessible repos: %w", err)
		}
		var batch []struct {
			FullName string `json:"full_name"`
			Archived bool   `json:"archived"`
		}
		if err := json.Unmarshal(a.Body, &batch); err != nil {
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
