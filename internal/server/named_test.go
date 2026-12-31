package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Wherever a deploy is listed, it goes by the change that it brought.
func TestListsNameDeploys(t *testing.T) {
	ts := newTestServer(t)
	const sha = "a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0"
	for _, body := range []string{
		`{"kind":"merge","repo":"acme/api","status":"succeeded","actor":"alice","ref":"` + sha + `","ts":"2026-07-01T10:00:00Z",
		  "title":"PR #7 merged: Cache prices","url":"https://github.com/acme/api/pull/7","dedup_key":"named:1"}`,
		`{"kind":"deploy","source":"helm","env":"prod","service":"api","status":"succeeded","ts":"2026-07-01T11:00:00Z",
		  "title":"helm upgrade api ./chart","artifact":"ghcr.io/acme/api:12-a1b2c3d","dedup_key":"named:2"}`,
		`{"kind":"alert","env":"prod","service":"api","status":"started","ts":"2026-07-01T11:05:00Z",
		  "title":"HighErrorRate","dedup_key":"named:3"}`,
	} {
		if resp, data := doRequest(t, http.MethodPost, ts.URL+"/ingest/generic", testToken, []byte(body)); resp.StatusCode != http.StatusCreated {
			t.Fatalf("ingest = %d %s", resp.StatusCode, data)
		}
	}
	at := url.QueryEscape("2026-07-01T11:05:00Z")
	for path, want := range map[string]string{
		"/api/v1/events?kind=deploy":            `"deployed":{"version":"12-a1b2c3d","ref":"a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0","number":"#7","title":"Cache prices","author":"alice","url":"https://github.com/acme/api/pull/7"}`,
		"/api/v1/blast?ts=" + at + "&window=1h": `"deployed":{"version":"12-a1b2c3d","ref":"a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0","number":"#7"`,
		"/feed?kind=deploy":                     `[prod] deploy api succeeded — Cache prices (#7 by alice)`,
	} {
		resp, body := doRequest(t, http.MethodGet, ts.URL+path, testToken, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
			t.Errorf("%s = %d without %s:\n%s", path, resp.StatusCode, want, body)
		}
	}
}
