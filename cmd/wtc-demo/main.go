//go:build js

// Command wtc-demo is the server behind the live demo: wtc itself, compiled to run
// in the visitor's browser with a made-up ledger. It isn't a supported way to run
// wtc.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"syscall/js"
	"time"

	"github.com/migueljfsc/wtc/internal/config"
	"github.com/migueljfsc/wtc/internal/demo"
	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/server"
	"github.com/migueljfsc/wtc/internal/store"
)

const (
	seedDays = 7
	// token signs every request in: the ledger is the visitor's own.
	token = "demo"
	// While the page is open a change goes to prod step by step, then it's quiet
	// for a while before the next one.
	stepPause   = 5 * time.Second
	changePause = time.Minute
)

// version is stamped at build time via -ldflags "-X main.version=...".
var version = "dev"

// main hands the server to the page through globalThis.wtcReady, then keeps
// shipping changes until the page is closed.
func main() {
	l, err := open("demo", time.Now())
	if err != nil {
		js.Global().Call("wtcFailed", err.Error())
		return
	}
	js.Global().Call("wtcReady", serve(l.handler))
	for {
		time.Sleep(stepPause)
		if err := l.next(time.Now()); err != nil {
			slog.Error("live change", "error", err)
		}
		if l.step%demo.LiveSteps == 0 {
			time.Sleep(changePause)
		}
	}
}

// ledger is a seeded, in-memory wtc.
type ledger struct {
	handler http.Handler
	run     string
	step    int
}

func open(name string, now time.Time) (*ledger, error) {
	st, err := store.Open(name)
	if err != nil {
		return nil, err
	}
	cfg := config.Default()
	cfg.Auth.APITokens = []string{token}
	cfg.Rules = []normalize.Rule{
		{Match: normalize.RuleMatch{Namespace: "pr-*"}, Set: normalize.RuleSet{Env: "{{ .namespace }}"}},
		{Match: normalize.RuleMatch{Cluster: "*"}, Set: normalize.RuleSet{Env: "{{ .cluster }}"}},
	}
	engine, err := normalize.NewEngine(cfg.Rules, normalize.WithOwnerResolver(demo.Owner))
	if err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}
	srv := server.New(st, server.Options{
		Tokens:        cfg.Auth.APITokens,
		Engine:        normalize.NewEngineHolder(engine),
		OwnerResolver: demo.Owner,
		Rules:         cfg.Rules,
		TagPatterns:   normalize.DefaultTagPatterns,
		EphemeralEnvs: cfg.Retention.Effective().EphemeralEnvPattern,
		ConfigView:    config.NewView(&cfg),
		Version:       version,
	}, slog.New(slog.DiscardHandler))

	l := &ledger{handler: srv.Handler(), run: model.NewID()}
	events, _ := demo.Events(now.UTC(), seedDays, l.run)
	for _, e := range events {
		if err := l.record(e); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// next ships one more step of the live change.
func (l *ledger) next(now time.Time) error {
	step := l.step
	l.step++
	return l.record(demo.Live(now.UTC(), l.run, step))
}

// record posts an event the way any other tool would. It leaves out the event's
// address: the repos and tools in the story are made up, so it leads nowhere.
func (l *ledger) record(event generic.Request) error {
	event.URL = ""
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, "/ingest/generic", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	var answer bytes.Buffer
	w := &response{header: http.Header{}, write: func(b []byte) { answer.Write(b) }}
	l.handler.ServeHTTP(w, req)
	if w.status >= 300 {
		return fmt.Errorf("record event: %d %s", w.status, answer.String())
	}
	return nil
}

// serve wraps the handler for the page. It takes a request {method, url, headers,
// body} and the callbacks {head(status, headers), chunk(bytes), end()}, and returns
// a function that cancels the request.
func serve(h http.Handler) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) any {
		in, out := args[0], args[1]
		ctx, cancel := context.WithCancel(context.Background())
		w := &response{
			header: http.Header{},
			head: func(status int, header http.Header) {
				fields := map[string]any{}
				for k := range header {
					fields[strings.ToLower(k)] = header.Get(k)
				}
				out.Call("head", status, fields)
			},
			write: func(b []byte) {
				chunk := js.Global().Get("Uint8Array").New(len(b))
				js.CopyBytesToJS(chunk, b)
				out.Call("chunk", chunk)
			},
		}
		req, err := request(ctx, in)
		stop := js.FuncOf(func(js.Value, []js.Value) any {
			cancel()
			return nil
		})
		// The page's call has to return before anything here can wait.
		go func() {
			defer stop.Release()
			defer cancel()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
			} else {
				h.ServeHTTP(w, req)
			}
			w.WriteHeader(http.StatusOK) // for a handler that wrote nothing
			out.Call("end")
		}()
		return stop
	})
}

func request(ctx context.Context, in js.Value) (*http.Request, error) {
	u, err := url.Parse(in.Get("url").String())
	if err != nil {
		return nil, err
	}
	var body io.Reader = http.NoBody
	if b := in.Get("body"); b.Type() == js.TypeString {
		body = strings.NewReader(b.String())
	}
	req, err := http.NewRequestWithContext(ctx, in.Get("method").String(), u.RequestURI(), body)
	if err != nil {
		return nil, err
	}
	headers := in.Get("headers")
	names := js.Global().Get("Object").Call("keys", headers)
	for i := range names.Length() {
		name := names.Index(i).String()
		req.Header.Set(name, headers.Get(name).String())
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return req, nil
}

// response is an http.ResponseWriter that passes everything on as it's written.
type response struct {
	header http.Header
	status int
	head   func(status int, header http.Header)
	write  func([]byte)
}

func (w *response) Header() http.Header { return w.header }

func (w *response) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	if w.head != nil {
		w.head(status, w.header)
	}
}

func (w *response) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	w.write(b)
	return len(b), nil
}

// Flush does nothing, but the live stream insists on being able to.
func (w *response) Flush() {}
