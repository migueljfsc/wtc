package notify

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

func failedDeploy() model.Event {
	return model.Event{
		ID: "01FAILED", TS: time.Now(), Source: model.SourceFlux,
		Kind: model.KindDeploy, Status: model.StatusFailed, Env: "prod", Service: "api", Title: "deploy api to prod",
	}
}

func knownFailure(reason string) *query.EventReport {
	e := failedDeploy()
	previous := e
	previous.TS = e.TS.Add(-73 * time.Hour)
	return &query.EventReport{Event: e, Reason: reason, Previous: &previous, Brought: &query.PendingService{Current: "sha-732a458", Next: "sha-7a72708"}}
}

func slackSays(t *testing.T, sink Sink, ev model.Event, report *query.EventReport, err error) string {
	t.Helper()
	url, bodies := received(t)
	sink.Type, sink.URL = SinkSlack, url
	subs, cerr := Compile([]Subscription{{Name: "test", Sink: sink}})
	if cerr != nil {
		t.Fatal(cerr)
	}
	d := NewDispatcher(subs, nil)
	d.Explain(func(context.Context, string) (*query.EventReport, error) { return report, err }, "")
	var body struct{ Text string }
	if err := json.Unmarshal(deliverOne(t, d, bodies, ev), &body); err != nil {
		t.Fatal(err)
	}
	return body.Text
}

func TestSlackSaysWhyADeployFailed(t *testing.T) {
	const first = "• *[prod]* deploy api *failed* — deploy api to prod"
	const last = "\n> *Last one that worked:* sha-732a458, 3 days before"
	onlyReason := knownFailure("boom")
	onlyReason.Previous, onlyReason.Brought = nil, nil
	tests := []struct {
		name   string
		sink   Sink
		report *query.EventReport
		err    error
		want   string
	}{
		{"on one line, escaped", Sink{}, knownFailure("missing <env>\n  DATABASE_URL"), nil, first + "\n> *Why:* missing &lt;env&gt; DATABASE_URL" + last},
		{"cut short", Sink{}, knownFailure(strings.Repeat("é", 500)), nil, first + "\n> *Why:* " + strings.Repeat("é", 299) + "…" + last},
		{"no reason given", Sink{}, knownFailure(""), nil, first + last},
		{"nothing worked before", Sink{}, onlyReason, nil, first + "\n> *Why:* boom"},
		{"switched off", Sink{OmitReason: true}, knownFailure("secret host"), nil, first + last},
		{"the lookup fails", Sink{}, nil, errors.New("database is gone"), first},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := slackSays(t, tt.sink, failedDeploy(), tt.report, tt.err); got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
	worked := failedDeploy()
	worked.Status = model.StatusSucceeded
	if got := slackSays(t, Sink{}, worked, knownFailure("boom"), nil); strings.Contains(got, "Why") || strings.Contains(got, "Last") {
		t.Errorf("a deploy that worked: %s", got)
	}
}

// Who hears of a failure wants to know when it is over, whatever else the subscription asks for.
func TestSlackSaysThatItWorksAgain(t *testing.T) {
	worked := failedDeploy()
	worked.Status = model.StatusSucceeded
	before := worked
	before.TS, before.Status = worked.TS.Add(-25*time.Minute), model.StatusFailed
	repaired, nothing := &query.EventReport{Event: worked, Repaired: &before}, &query.EventReport{Event: worked}
	const want = "• *[prod]* deploy api *succeeded* — deploy api to prod\n> *Works again*, it was broken for 25 min"
	if got := slackSays(t, Sink{}, worked, repaired, nil); got != want {
		t.Errorf("got\n%s", got)
	}

	for name, c := range map[string]struct {
		match  Match
		sink   string
		report *query.EventReport
		change func(*model.Event)
		hears  bool
	}{
		"failures":                 {Match{Status: "failed"}, SinkSlack, repaired, nil, true},
		"failures of deploys only": {Match{Status: "failed", Kind: "deploy"}, SinkSlack, repaired, func(e *model.Event) { e.Kind = model.KindRollback }, true},
		"nothing had failed":       {Match{Status: "failed"}, SinkSlack, nothing, nil, false},
		"nobody can tell":          {Match{Status: "failed"}, SinkSlack, nil, nil, false},
		"elsewhere":                {Match{Status: "failed", Env: "staging"}, SinkSlack, repaired, nil, false},
		"a build":                  {Match{Status: "failed"}, SinkSlack, repaired, func(e *model.Event) { e.Kind = model.KindBuild }, false},
		"a webhook":                {Match{Status: "failed"}, SinkWebhook, repaired, nil, false},
		"what starts":              {Match{Status: "started"}, SinkSlack, repaired, nil, false},
	} {
		url, bodies := received(t)
		subs, err := Compile([]Subscription{
			{Name: "test", Match: c.match, Sink: Sink{Type: c.sink, URL: url}},
			{Name: "last", Match: Match{Service: "last"}, Sink: Sink{Type: SinkSlack, URL: url}},
		})
		if err != nil {
			t.Fatal(err)
		}
		d := NewDispatcher(subs, nil)
		d.Explain(func(context.Context, string) (*query.EventReport, error) {
			if c.report == nil {
				return nil, errors.New("database is gone")
			}
			return c.report, nil
		}, "")
		ev := worked
		if c.change != nil {
			c.change(&ev)
		}
		last := worked
		last.Service, last.Title, last.Kind = "last", "the last one", model.KindBuild
		ctx, cancel := context.WithCancel(t.Context())
		go d.Run(ctx)
		d.Enqueue(ev, false)
		d.Enqueue(last, false)
		body := string(<-bodies)
		cancel()
		if hears := strings.Contains(body, "Works again"); hears != c.hears || !hears && !strings.Contains(body, "the last one") {
			t.Errorf("%s: %s", name, body)
		}
	}
}

func TestOnlyNewsIsSent(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		began time.Duration // ago
		age   time.Duration
		ev    model.Event
		want  string // "" for nothing
	}{
		"now":                          {48 * time.Hour, 0, failedDeploy(), "*failed* —"},
		"while wtc was down":           {48 * time.Hour, 5*time.Hour + time.Minute, failedDeploy(), "*failed*, 5 h ago —"},
		"a week ago":                   {480 * time.Hour, 168 * time.Hour, failedDeploy(), ""},
		"before wtc was there":         {time.Minute, 2 * time.Hour, failedDeploy(), ""},
		"an alert that fires for days": {time.Minute, 72 * time.Hour, model.Event{Kind: model.KindAlert, Status: model.StatusStarted, Title: "HighErrorRate"}, "*firing* —"},
		"one that is over":             {time.Minute, 72 * time.Hour, model.Event{Kind: model.KindAlert, Status: model.StatusSucceeded}, ""},
	} {
		url, bodies := received(t)
		d := testDispatcher(t, SinkSlack, url)
		d.OnlyNews(now.Add(-c.began))
		c.ev.TS = now.Add(-c.age)
		ctx, cancel := context.WithCancel(t.Context())
		d.Enqueue(c.ev, false)
		if queued := len(d.queue) > 0; queued != (c.want != "") {
			t.Errorf("%s: sent = %v", name, queued)
		} else if queued {
			go d.Run(ctx)
			if got := string(<-bodies); !strings.Contains(got, c.want) {
				t.Errorf("%s: %s", name, got)
			}
		}
		cancel()
	}
}

func TestOmitReasonIsForSlack(t *testing.T) {
	_, err := Compile([]Subscription{{Sink: Sink{Type: SinkWebhook, URL: "https://x.acme.dev", OmitReason: true}}})
	if err == nil || !strings.Contains(err.Error(), "omit_reason") {
		t.Errorf("err = %v", err)
	}
}
