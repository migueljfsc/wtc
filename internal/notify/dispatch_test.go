package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

func TestCompileValidation(t *testing.T) {
	tests := []struct {
		name    string
		sub     Subscription
		wantErr string
	}{
		{"slack ok", Subscription{Sink: Sink{Type: "slack", URL: "https://hooks.slack.com/x"}}, ""},
		{"webhook ok", Subscription{Sink: Sink{Type: "webhook", URL: "https://example.com/hook", Token: "t"}}, ""},
		{"grafana ok", Subscription{Sink: Sink{Type: "grafana-annotation", URL: "http://grafana:3000", Token: "t", Tags: []string{"deploys"}}}, ""},
		{"missing type", Subscription{Sink: Sink{URL: "https://x"}}, "type is required"},
		{"unknown type", Subscription{Sink: Sink{Type: "pagerduty", URL: "https://x"}}, "unknown type"},
		{"slack missing url", Subscription{Sink: Sink{Type: "slack"}}, "url"},
		{"slack stray token", Subscription{Sink: Sink{Type: "slack", URL: "https://x", Token: "t"}}, "do not apply"},
		{"webhook stray tags", Subscription{Sink: Sink{Type: "webhook", URL: "https://x", Tags: []string{"a"}}}, "do not apply"},
		{"grafana missing token", Subscription{Sink: Sink{Type: "grafana-annotation", URL: "http://x"}}, "token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Compile([]Subscription{tt.sub})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Compile: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Compile err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestSubscriptionMatch(t *testing.T) {
	ev := model.Event{
		Env: "prod", Service: "api", Repo: "acme/api",
		Kind: model.KindDeploy, Status: model.StatusFailed,
		Places: []model.Place{{Env: "prod", Service: "api"}, {Env: "qa", Service: "web", Owner: "shop"}},
	}
	tests := []struct {
		name  string
		match Match
		want  bool
	}{
		{"empty matches everything", Match{}, true},
		{"env exact", Match{Env: "prod"}, true},
		{"env glob", Match{Env: "pr*"}, true},
		{"env miss", Match{Env: "staging"}, false},
		{"kind+status", Match{Kind: "deploy", Status: "failed"}, true},
		{"status miss", Match{Kind: "deploy", Status: "succeeded"}, false},
		{"repo two-segment glob", Match{Repo: "acme/*"}, true},
		{"repo star is single-segment", Match{Repo: "*"}, false}, // acme/api has a /
		{"repo doublestar", Match{Repo: "**"}, true},
		{"service", Match{Service: "api"}, true},
		{"another place it changes", Match{Env: "qa", Service: "web", Owner: "shop"}, true},
		{"parts of two places", Match{Env: "qa", Service: "api"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := Compile([]Subscription{{Match: tt.match, Sink: Sink{Type: "slack", URL: "https://x"}}})
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			if got := c.subs[0].matches(ev); got != tt.want {
				t.Fatalf("matches = %v, want %v", got, tt.want)
			}
		})
	}
}

// notifyEvent is a stored-shape event (post-merge, no payload).
func notifyEvent() model.Event {
	return model.Event{
		ID: model.NewID(), TS: time.Now().UTC(), IngestedAt: time.Now().UTC(),
		Source: model.SourceGeneric, Kind: model.KindDeploy, Status: model.StatusSucceeded,
		Env: "prod", Service: "api", Title: "deploy api v1.2.3",
		URL: "https://ci.example.com/run/42", DedupKey: "t:notify",
	}
}

// testDispatcher builds a dispatcher with instant retries for one sink URL.
func testDispatcher(t *testing.T, sinkType, url string) *Dispatcher {
	t.Helper()
	c, err := Compile([]Subscription{{
		Name: "test-sub",
		Sink: Sink{Type: sinkType, URL: url, Token: tokenFor(sinkType)},
	}})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	d := NewDispatcher(c, nil)
	d.backoff = []time.Duration{0, 0, 0}
	return d
}

func tokenFor(sinkType string) string {
	if sinkType == SinkGrafana {
		return "glsa_secret"
	}
	return ""
}

func TestDispatcherWebhookDelivery(t *testing.T) {
	got := make(chan WebhookPayload, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p WebhookPayload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Errorf("decode: %v", err)
		}
		got <- p
	}))
	defer srv.Close()

	d := testDispatcher(t, SinkWebhook, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.Run(ctx)

	ev := notifyEvent()
	d.Enqueue(ev, true)

	select {
	case p := <-got:
		if p.Notification != "test-sub" || !p.Transition {
			t.Fatalf("payload = %+v, want test-sub/transition", p)
		}
		if p.Event.ID != ev.ID || p.Event.Env != "prod" {
			t.Fatalf("event = %+v", p.Event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("webhook delivery never arrived")
	}
}

func TestDispatcherRetriesThenDrops(t *testing.T) {
	droppedBefore := testutil.ToFloat64(metrics.NotifyDropped.WithLabelValues("test-sub", "webhook", "retries_exhausted"))

	var mu sync.Mutex
	attempts := 0
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
		if n == 4 {
			close(done)
		}
	}))
	defer srv.Close()

	d := testDispatcher(t, SinkWebhook, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.Run(ctx)

	d.Enqueue(notifyEvent(), false)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("want 4 attempts, got %d", attempts)
	}
	// The dropped counter moves after the last failed attempt returns.
	deadline := time.Now().Add(5 * time.Second)
	for testutil.ToFloat64(metrics.NotifyDropped.WithLabelValues("test-sub", "webhook", "retries_exhausted"))-droppedBefore != 1 {

		if time.Now().After(deadline) {
			t.Fatal("dropped counter never moved")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDispatcherCountersBeginAtZero(t *testing.T) {
	c, err := Compile([]Subscription{{Name: "never-sent", Sink: Sink{Type: SinkWebhook, URL: "http://127.0.0.1:0"}}})
	if err != nil {
		t.Fatal(err)
	}
	metrics.NotifySent.Reset()
	metrics.NotifyDropped.Reset()
	NewDispatcher(c, nil)
	if n := testutil.CollectAndCount(metrics.NotifySent); n != 1 {
		t.Errorf("%d series for sent, want 1", n)
	}
	if n := testutil.CollectAndCount(metrics.NotifyDropped); n != 2 {
		t.Errorf("%d series for dropped, want one for each reason", n)
	}
}

func TestDispatcherQueueFullDrops(t *testing.T) {
	droppedBefore := testutil.ToFloat64(metrics.NotifyDropped.WithLabelValues("test-sub", "webhook", "queue_full"))

	d := testDispatcher(t, SinkWebhook, "http://127.0.0.1:0/never-called")
	// No Run(): the queue only fills. queueSize sends fit, one more drops.
	for i := 0; i < queueSize+3; i++ {
		d.Enqueue(notifyEvent(), false)
	}
	if got := testutil.ToFloat64(metrics.NotifyWaiting); got != queueSize {
		t.Errorf("%v waiting, want %d", got, queueSize)
	}
	if got := testutil.ToFloat64(metrics.NotifyDropped.WithLabelValues("test-sub", "webhook", "queue_full")) - droppedBefore; got != 3 {
		t.Fatalf("queue_full drops = %v, want 3", got)
	}
}

func TestDispatcherSkipsNonMatching(t *testing.T) {
	c, err := Compile([]Subscription{{
		Name:  "prod-only",
		Match: Match{Env: "prod"},
		Sink:  Sink{Type: "webhook", URL: "http://127.0.0.1:0/never-called"},
	}})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	d := NewDispatcher(c, nil)
	ev := notifyEvent()
	ev.Env = "staging"
	d.Enqueue(ev, false)
	if len(d.queue) != 0 {
		t.Fatal("non-matching event was queued")
	}
}

func TestGrafanaAnnotationRequest(t *testing.T) {
	type capture struct {
		path, auth string
		body       grafanaAnnotation
	}
	got := make(chan capture, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a grafanaAnnotation
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			t.Errorf("decode: %v", err)
		}
		got <- capture{path: r.URL.Path, auth: r.Header.Get("Authorization"), body: a}
	}))
	defer srv.Close()

	d := testDispatcher(t, SinkGrafana, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.Run(ctx)

	ev := notifyEvent()
	ev.Places = []model.Place{{Env: "prod", Service: "api"}, {Env: "qa", Service: "api"}}
	d.Enqueue(ev, false)

	select {
	case c := <-got:
		if c.path != "/api/annotations" {
			t.Fatalf("path = %s", c.path)
		}
		if c.auth != "Bearer glsa_secret" {
			t.Fatalf("auth = %q", c.auth)
		}
		if c.body.Time != ev.TS.UnixMilli() {
			t.Fatalf("time = %d, want %d", c.body.Time, ev.TS.UnixMilli())
		}
		want := []string{"wtc", "deploy", "env:prod", "env:qa", "service:api"}
		if len(c.body.Tags) != len(want) {
			t.Fatalf("tags = %v, want %v", c.body.Tags, want)
		}
		for i, tag := range want {
			if c.body.Tags[i] != tag {
				t.Fatalf("tags = %v, want %v", c.body.Tags, want)
			}
		}
		if !strings.Contains(c.body.Text, "deploy api v1.2.3") {
			t.Fatalf("text = %q", c.body.Text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("grafana delivery never arrived")
	}
}

func TestSlackNamesWhatWasDeployed(t *testing.T) {
	deploy := func(change func(*model.Event)) delivery {
		ev := notifyEvent()
		ev.Source, ev.Actor, ev.URL = model.SourceFlux, "flux", ""
		ev.Title = "Kustomization prod/api: Deployment api configured"
		ev.Deployed = &model.Deployed{Version: "103-d129238", Number: "#6", Title: "Fix the price cache", Author: "bob", URL: "https://github.com/acme/api/pull/6"}
		change(&ev)
		return delivery{ev: ev, report: &query.EventReport{Event: ev, Brought: &query.PendingService{Total: 1}}}
	}
	several := deploy(func(*model.Event) {})
	several.report.Brought.Total = 3
	back := deploy(func(e *model.Event) {
		e.Kind, e.Actor, e.Deployed.Version = model.KindRollback, "dave", "101-08f50e5"
	})
	back.report.Brought = &query.PendingService{Total: 3, Back: true}
	for name, tc := range map[string]struct {
		dl   delivery
		want string
	}{
		"by Flux":         {deploy(func(*model.Event) {}), "• *[prod]* deploy api 103-d129238 *succeeded* — <https://github.com/acme/api/pull/6|Fix the price cache (#6 by bob)>"},
		"several changes": {several, "• *[prod]* deploy api 103-d129238 *succeeded* — <https://github.com/acme/api/pull/6|Fix the price cache (#6 by bob)> and 2 more"},
		"a rollback":      {back, "• *[prod]* rollback api 101-08f50e5 by dave *succeeded* — <https://github.com/acme/api/pull/6|back to Fix the price cache (#6 by bob)>"},
		"change unknown": {deploy(func(e *model.Event) { e.Deployed = &model.Deployed{Version: "614e25f"} }),
			"• *[prod]* deploy api 614e25f *succeeded* — Kustomization prod/api: Deployment api configured"},
		"nothing known": {delivery{ev: notifyEvent()}, "• *[prod]* deploy api *succeeded* — <https://ci.example.com/run/42|deploy api v1.2.3>"},
		"somebody's own title": {deploy(func(e *model.Event) {
			*e = notifyEvent()
			e.Actor, e.Title, e.Deployed = "alice", "ship <api> & co", &model.Deployed{Version: "1.2.3"}
		}), "• *[prod]* deploy api 1.2.3 by alice *succeeded* — <https://ci.example.com/run/42|ship &lt;api&gt; &amp; co>"},
		"several places": {deploy(func(e *model.Event) {
			e.Deployed, e.Title = nil, "all of it"
			e.Places = []model.Place{{Env: "prod", Service: "api"}, {Env: "staging", Service: "web"}}
		}), "• *[prod, staging]* deploy api, web *succeeded* — all of it"},
		"an alert that is over": {deploy(func(e *model.Event) {
			e.Kind, e.Source, e.Actor, e.Deployed, e.Title = model.KindAlert, model.SourceAlertmanager, "alertmanager", nil, "HighErrorRate"
		}), "• *[prod]* alert api *resolved* — HighErrorRate"},
	} {
		if got := slackText(tc.dl); got != tc.want {
			t.Errorf("%s: got\n%s\nwant\n%s", name, got, tc.want)
		}
	}
}

// A subscription to deploys hears about each of them once, when it is over.
func TestWhatIsSent(t *testing.T) {
	event := func(kind model.Kind, status model.Status) model.Event {
		e := notifyEvent()
		e.Kind, e.Status = kind, status
		return e
	}
	for name, tc := range map[string]struct {
		match Match
		ev    model.Event
		want  bool
	}{
		"begun":                    {Match{Kind: "deploy"}, event(model.KindDeploy, model.StatusStarted), false},
		"over":                     {Match{Kind: "deploy"}, event(model.KindDeploy, model.StatusSucceeded), true},
		"failed":                   {Match{Kind: "deploy"}, event(model.KindDeploy, model.StatusFailed), true},
		"begun, any kind":          {Match{}, event(model.KindBuild, model.StatusStarted), false},
		"begun, asked for":         {Match{Kind: "deploy", Status: "started"}, event(model.KindDeploy, model.StatusStarted), true},
		"begun, any status":        {Match{Kind: "deploy", Status: "*"}, event(model.KindDeploy, model.StatusStarted), true},
		"an alert":                 {Match{Kind: "alert"}, event(model.KindAlert, model.StatusStarted), true},
		"an alert, any kind":       {Match{}, event(model.KindAlert, model.StatusStarted), true},
		"a rollback is a deploy":   {Match{Kind: "deploy"}, event(model.KindRollback, model.StatusSucceeded), true},
		"a deploy is no rollback":  {Match{Kind: "rollback"}, event(model.KindDeploy, model.StatusSucceeded), false},
		"a rollback":               {Match{Kind: "rollback"}, event(model.KindRollback, model.StatusSucceeded), true},
		"a rollback is no removal": {Match{Kind: "removal"}, event(model.KindRollback, model.StatusSucceeded), false},
	} {
		c, err := Compile([]Subscription{{Match: tc.match, Sink: Sink{Type: SinkSlack, URL: "https://x"}}})
		if err != nil {
			t.Fatal(err)
		}
		if got := c.subs[0].matches(tc.ev); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// A poller can report the pull request after Flux has deployed it.
func TestWaitsForTheNameOfADeploy(t *testing.T) {
	known := &model.Deployed{Version: "103-d129238", Number: "#6", Title: "Fix the price cache", Author: "bob"}
	unknown := &model.Deployed{Version: "614e25f", Unknown: true}
	for name, tc := range map[string]struct {
		sink     string
		status   model.Status
		patience time.Duration
		learns   int // at which look
		looks    int
		want     string
	}{
		"known at once": {SinkSlack, model.StatusSucceeded, time.Minute, 1, 1, "Fix the price cache"},
		"known later":   {SinkSlack, model.StatusSucceeded, time.Minute, 3, 3, "Fix the price cache"},
		"never known":   {SinkSlack, model.StatusSucceeded, 0, 9, 1, "614e25f"},
		"it failed":     {SinkSlack, model.StatusFailed, time.Minute, 3, 1, "614e25f"},
		"for a webhook": {SinkWebhook, model.StatusSucceeded, time.Minute, 3, 1, "614e25f"},
		"for a graph":   {SinkGrafana, model.StatusSucceeded, time.Minute, 2, 2, "Fix the price cache"},
	} {
		t.Run(name, func(t *testing.T) {
			url, bodies := received(t)
			d := testDispatcher(t, tc.sink, url)
			looks := 0
			ev := notifyEvent()
			ev.Status, ev.Title = tc.status, "Kustomization prod/api: Deployment api configured"
			d.Explain(func(context.Context, string) (*query.EventReport, error) {
				looks++
				e := ev
				e.Deployed = unknown
				if looks >= tc.learns {
					e.Deployed = known
				}
				return &query.EventReport{Event: e}, nil
			}, "")
			d.patience, d.lookAgain = tc.patience, time.Millisecond
			if body := string(deliverOne(t, d, bodies, ev)); !strings.Contains(body, tc.want) || looks != tc.looks {
				t.Errorf("%d looks, sent %s", looks, body)
			}
		})
	}
}

// TestGrafanaFixtureShape locks the sink to the captured real round-trip
// (testdata/grafana/, Grafana 11.3.0): the frozen request must parse
// losslessly into the sink's own body type, and the frozen response is the
// accept shape the live test observed.
func TestGrafanaFixtureShape(t *testing.T) {
	reqRaw, err := os.ReadFile("../../testdata/grafana/annotation-request.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(reqRaw))
	dec.DisallowUnknownFields() // a key the sink doesn't produce means drift
	var a grafanaAnnotation
	if err := dec.Decode(&a); err != nil {
		t.Fatalf("request fixture no longer matches sink body type: %v", err)
	}
	if a.Time == 0 || len(a.Tags) == 0 || a.Text == "" {
		t.Fatalf("request fixture missing fields: %+v", a)
	}
	if a.Tags[0] != "wtc" {
		t.Fatalf("tags = %v, want leading wtc", a.Tags)
	}

	respRaw, err := os.ReadFile("../../testdata/grafana/annotation-response.json")
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		ID      int64  `json:"id"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(respRaw, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ID == 0 || resp.Message != "Annotation added" {
		t.Fatalf("response fixture = %+v", resp)
	}
}
