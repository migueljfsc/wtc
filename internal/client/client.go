// Package client is the thin HTTP client every CLI subcommand (except serve)
// uses to talk to the serve API. The CLI never opens the DB file directly.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/server"
	"github.com/migueljfsc/wtc/internal/store"
)

const (
	// requestTimeout covers one API call; downloads have none.
	requestTimeout = 30 * time.Second
	// maxErrorBytes is how much of an error reply is read.
	maxErrorBytes = 4096
)

// Client talks to a running `wtc serve`.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// New builds a client for base (e.g. http://localhost:8484).
func New(base, token string) *Client {
	return &Client{
		base:  strings.TrimRight(base, "/"),
		token: token,
		http:  &http.Client{Timeout: requestTimeout},
	}
}

// send performs one request and turns an error status into an error. The caller
// closes the response body.
func (c *Client) send(hc *http.Client, req *http.Request) (*http.Response, error) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		if wrapped := (*url.Error)(nil); errors.As(err, &wrapped) {
			err = wrapped.Err // without the whole query in the message
		}
		return nil, fmt.Errorf("wtc server unreachable at %s (set WTC_SERVER or --server to change it): %w", c.base, err)
	}
	if resp.StatusCode < http.StatusBadRequest {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized {
		if c.token == "" {
			return nil, fmt.Errorf("the wtc server at %s needs an API token; set WTC_API_TOKEN or --token", c.base)
		}
		return nil, fmt.Errorf("the wtc server at %s doesn't accept this API token; check WTC_API_TOKEN or --token", c.base)
	}
	var apiErr server.ErrorResponse
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
	if json.Unmarshal(data, &apiErr) == nil && apiErr.Error != "" {
		return nil, fmt.Errorf("server: %s (HTTP %d)", apiErr.Error, resp.StatusCode)
	}
	return nil, fmt.Errorf("server: HTTP %d", resp.StatusCode)
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.send(c.http, req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// IngestGeneric posts one event to /ingest/generic.
func (c *Client) IngestGeneric(ctx context.Context, req generic.Request) (server.IngestResponse, error) {
	var out server.IngestResponse
	err := c.do(ctx, http.MethodPost, "/ingest/generic", req, &out)
	return out, err
}

// Gone tells what would be gone with some envs, clusters or services.
func (c *Client) Gone(ctx context.Context, params url.Values) (server.GoneResponse, error) {
	var out server.GoneResponse
	err := c.do(ctx, http.MethodGet, "/api/gone?"+params.Encode(), nil, &out)
	return out, err
}

// RecordGone records that they are gone.
func (c *Client) RecordGone(ctx context.Context, req server.GoneRequest) (server.GoneResponse, error) {
	var out server.GoneResponse
	err := c.do(ctx, http.MethodPost, "/api/gone", req, &out)
	return out, err
}

// Events queries /api/events with the given query parameters.
func (c *Client) Events(ctx context.Context, params url.Values) (server.EventsResponse, error) {
	var out server.EventsResponse
	path := "/api/events"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// Doctor fetches the source-health report.
func (c *Client) Doctor(ctx context.Context) (store.DoctorReport, error) {
	var out store.DoctorReport
	err := c.do(ctx, http.MethodGet, "/api/doctor", nil, &out)
	return out, err
}

// Config fetches the effective config: redacted static snapshot plus
// the live normalization parts. Secrets arrive masked — the server never
// sends values.
func (c *Client) Config(ctx context.Context) (server.ConfigResponse, error) {
	var out server.ConfigResponse
	err := c.do(ctx, http.MethodGet, "/api/config", nil, &out)
	return out, err
}

// Where fetches a change's BUILD → INTENT → APPLIED journey.
func (c *Client) Where(ctx context.Context, ref string) (query.WhereReport, error) {
	var out query.WhereReport
	err := c.do(ctx, http.MethodGet, "/api/where/"+url.PathEscape(ref), nil, &out)
	return out, err
}

// Event reports on one event.
func (c *Client) Event(ctx context.Context, id string) (query.EventReport, error) {
	var out query.EventReport
	err := c.do(ctx, http.MethodGet, "/api/events/"+url.PathEscape(id), nil, &out)
	return out, err
}

// Resolve says that an alert is over.
func (c *Client) Resolve(ctx context.Context, id string, req server.ResolveRequest) (server.ResolveResponse, error) {
	var out server.ResolveResponse
	err := c.do(ctx, http.MethodPost, "/api/events/"+url.PathEscape(id)+"/resolve", req, &out)
	return out, err
}

// Diff compares two environments. A non-zero at reconstructs the comparison
// as of that instant (point-in-time state).
func (c *Client) Diff(ctx context.Context, a, b string, at time.Time) (query.DiffReport, error) {
	var out query.DiffReport
	params := url.Values{"a": {a}, "b": {b}}
	if !at.IsZero() {
		params.Set("at", model.FormatTS(at))
	}
	err := c.do(ctx, http.MethodGet, "/api/diff?"+params.Encode(), nil, &out)
	return out, err
}

// Facets lists the values the ledger knows per dimension.
func (c *Client) Facets(ctx context.Context) (store.Facets, error) {
	var out store.Facets
	err := c.do(ctx, http.MethodGet, "/api/facets", nil, &out)
	return out, err
}

// Overdue fetches what should have happened by now and didn't.
func (c *Client) Overdue(ctx context.Context, params url.Values) (query.OverdueReport, error) {
	var out query.OverdueReport
	err := c.do(ctx, http.MethodGet, "/api/overdue?"+params.Encode(), nil, &out)
	return out, err
}

// Pending fetches what promoting one environment to another would ship.
func (c *Client) Pending(ctx context.Context, params url.Values) (server.PendingResponse, error) {
	var out server.PendingResponse
	err := c.do(ctx, http.MethodGet, "/api/pending?"+params.Encode(), nil, &out)
	return out, err
}

// Around fetches the changes in a window before an instant (ts) or before
// an event (id) — typically an alert.
func (c *Client) Around(ctx context.Context, params url.Values) (server.EventsResponse, error) {
	var out server.EventsResponse
	err := c.do(ctx, http.MethodGet, "/api/around?"+params.Encode(), nil, &out)
	return out, err
}

// Blast fetches the ranked suspect changes for an alert anchor (id or ts) —
// or, anchored on a change, the alerts that fired after it.
func (c *Client) Blast(ctx context.Context, params url.Values) (query.BlastReport, error) {
	var out query.BlastReport
	err := c.do(ctx, http.MethodGet, "/api/blast?"+params.Encode(), nil, &out)
	return out, err
}

// DORA fetches change-failure rate and MTTR over a window (overall, per env,
// per owner).
func (c *Client) DORA(ctx context.Context, params url.Values) (query.DORAReport, error) {
	var out query.DORAReport
	err := c.do(ctx, http.MethodGet, "/api/dora?"+params.Encode(), nil, &out)
	return out, err
}

// Changesets lists the logical changes (grouped by app sha) active in a window.
func (c *Client) Changesets(ctx context.Context, params url.Values) (query.ChangesetsReport, error) {
	var out query.ChangesetsReport
	err := c.do(ctx, http.MethodGet, "/api/changesets?"+params.Encode(), nil, &out)
	return out, err
}

// PreviewRules says what a rule set would change about the stored events.
func (c *Client) PreviewRules(ctx context.Context, rules []normalize.Rule) (store.Relabelling, error) {
	var out store.Relabelling
	err := c.do(ctx, http.MethodPost, "/api/config/rules/preview", map[string]any{"rules": rules}, &out)
	return out, err
}

// Explain fetches the per-field inference trace for an event.
func (c *Client) Explain(ctx context.Context, id string) (server.ExplainReport, error) {
	var out server.ExplainReport
	err := c.do(ctx, http.MethodGet, "/api/explain/"+url.PathEscape(id), nil, &out)
	return out, err
}

// Download streams a raw GET endpoint (export, backup) into w and returns
// the bytes written. Unlike do() it uses a client without an overall timeout
// — a large ledger streams for as long as it needs; cancel via ctx.
func (c *Client) Download(ctx context.Context, path string, w io.Writer) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	resp, err := c.send(&http.Client{}, req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	n, err := io.Copy(w, resp.Body)
	if err != nil {
		return n, fmt.Errorf("stream response: %w", err)
	}
	return n, nil
}

// Handoff fetches what whoever takes over should know.
func (c *Client) Handoff(ctx context.Context, params url.Values) (query.HandoffReport, error) {
	var out query.HandoffReport
	err := c.do(ctx, http.MethodGet, "/api/handoff?"+params.Encode(), nil, &out)
	return out, err
}
