//go:build js

package main

import (
	"encoding/json"
	"strings"
	"syscall/js"
	"testing"
	"time"
)

// Run under Node: see deploy/demo/go-js-exec.sh.

type reply struct {
	status  int
	headers js.Value
	chunks  chan string
	ended   chan struct{}
	cancel  js.Value
}

// ask sends a request the way the page does.
func ask(t *testing.T, serve js.Func, method, url, body string) *reply {
	t.Helper()
	r := &reply{chunks: make(chan string, 1000), ended: make(chan struct{})}
	started := make(chan struct{})
	head := js.FuncOf(func(_ js.Value, args []js.Value) any {
		r.status, r.headers = args[0].Int(), args[1]
		close(started)
		return nil
	})
	chunk := js.FuncOf(func(_ js.Value, args []js.Value) any {
		b := make([]byte, args[0].Length())
		js.CopyBytesToGo(b, args[0])
		r.chunks <- string(b)
		return nil
	})
	end := js.FuncOf(func(js.Value, []js.Value) any {
		close(r.ended)
		return nil
	})
	r.cancel = serve.Invoke(
		map[string]any{"method": method, "url": url, "headers": map[string]any{"Content-Type": "application/json"}, "body": body},
		map[string]any{"head": head, "chunk": chunk, "end": end},
	)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s %s: no answer", method, url)
	}
	return r
}

func (r *reply) body(t *testing.T) string {
	t.Helper()
	select {
	case <-r.ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the answer never ended")
	}
	close(r.chunks)
	var b strings.Builder
	for c := range r.chunks {
		b.WriteString(c)
	}
	return b.String()
}

func getJSON(t *testing.T, serve js.Func, url string, into any) {
	t.Helper()
	r := ask(t, serve, "GET", url, "")
	body := r.body(t)
	if r.status != 200 {
		t.Fatalf("GET %s: %d %s", url, r.status, body)
	}
	if err := json.Unmarshal([]byte(body), into); err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
}

func start(t *testing.T) (*ledger, js.Func) {
	t.Helper()
	l, err := open(t.Name(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return l, serve(l.handler)
}

func TestAnswersEveryPage(t *testing.T) {
	_, serve := start(t)

	var events struct {
		Events []struct{ Ref, Env, Owner string }
	}
	getJSON(t, serve, "/api/v1/events?kind=deploy&env=prod&limit=5", &events)
	if len(events.Events) == 0 || events.Events[0].Owner == "" {
		t.Fatalf("prod deploys with an owner: got %+v", events.Events)
	}

	var where struct {
		Envs []struct{ Env string }
	}
	getJSON(t, serve, "/api/v1/where/"+events.Events[0].Ref[:7], &where)
	if len(where.Envs) < 3 {
		t.Errorf("a prod commit is traced through %d envs, want 3", len(where.Envs))
	}

	var matrix struct{ Services []any }
	getJSON(t, serve, "/api/v1/matrix", &matrix)
	if len(matrix.Services) != 5 {
		t.Errorf("%d services on the board, want 5", len(matrix.Services))
	}

	var diff struct{ Rows []any }
	getJSON(t, serve, "/api/v1/diff?a=staging&b=prod", &diff)
	if len(diff.Rows) == 0 {
		t.Error("staging and prod don't differ")
	}

	getJSON(t, serve, "/api/v1/events?q=receipts", &events)
	if len(events.Events) == 0 {
		t.Error("search finds nothing")
	}

	for _, url := range []string{
		"/api/v1/auth/verify", "/api/v1/version", "/api/v1/facets", "/api/v1/changesets",
		"/api/v1/dora", "/api/v1/doctor", "/api/v1/config",
		"/api/v1/stats/activity", "/api/v1/stats/deploys",
	} {
		getJSON(t, serve, url, &struct{}{})
	}
}

func TestRulesCanBeEdited(t *testing.T) {
	_, serve := start(t)
	r := ask(t, serve, "PUT", "/api/v1/config/rules", `{"rules":[{"match":{"cluster":"dev"},"set":{"env":"sandbox"}}]}`)
	if body := r.body(t); r.status != 200 || !strings.Contains(body, "sandbox") {
		t.Fatalf("%d %s", r.status, body)
	}
}

func TestErrorsReachThePage(t *testing.T) {
	_, serve := start(t)
	r := ask(t, serve, "GET", "/api/v1/diff", "")
	if body := r.body(t); r.status != 400 || !strings.Contains(body, "error") {
		t.Fatalf("%d %s", r.status, body)
	}
	if ct := r.headers.Get("content-type").String(); ct != "application/json" {
		t.Errorf("content type %q", ct)
	}
}

func TestLiveChangesAreStreamed(t *testing.T) {
	l, serve := start(t)
	r := ask(t, serve, "GET", "/api/v1/stream", "")
	for range 2 { // the merge, then its build
		if err := l.next(time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for got := ""; !strings.Contains(got, `"kind":"build"`); {
		select {
		case c := <-r.chunks:
			got += c
		case <-time.After(5 * time.Second):
			t.Fatalf("no build on the stream, only %q", got)
		}
	}
	r.cancel.Invoke()
	select {
	case <-r.ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlives the page's request")
	}
}

// The repos and tools in the story are made up, so a link would lead to an error page.
func TestNoLinksToMadeUpPlaces(t *testing.T) {
	l, serve := start(t)
	if err := l.next(time.Now()); err != nil { // a live merge
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/events?limit=1000", "/api/v1/pending?from=staging&to=prod"} {
		r := ask(t, serve, "GET", path, "")
		if body := r.body(t); r.status != 200 || strings.Contains(body, "acme.dev") || strings.Contains(body, "https://github.com/acme") {
			t.Errorf("%s: status %d, or it links to a made-up place", path, r.status)
		}
	}
}
