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
		ID: "01FAILED", TS: time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC), Source: model.SourceFlux,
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
	d.ExplainFailures(func(context.Context, string) (*query.EventReport, error) { return report, err })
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

func TestOmitReasonIsForSlack(t *testing.T) {
	_, err := Compile([]Subscription{{Sink: Sink{Type: SinkWebhook, URL: "https://x.acme.dev", OmitReason: true}}})
	if err == nil || !strings.Contains(err.Error(), "omit_reason") {
		t.Errorf("err = %v", err)
	}
}
