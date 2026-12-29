package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

func firingAlert() model.Event {
	return model.Event{
		ID: "01ALERT", TS: time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC), Source: model.SourceAlertmanager,
		Kind: model.KindAlert, Status: model.StatusStarted, Env: "prod", Service: "api",
		Title: "HighErrorRate firing on api (prod)", URL: "https://alerts.acme.dev/1",
	}
}

func knownCause() *query.Cause {
	a := firingAlert()
	return &query.Cause{
		Event: &model.Event{
			ID: "01DEPLOY", TS: a.TS.Add(-12 * time.Minute), Kind: model.KindDeploy, Status: model.StatusSucceeded,
			Env: "prod", Service: "api", Actor: "alice", Title: "deploy api to prod (sha-7a72708)",
		},
		Others: 2, WindowMS: (2 * time.Hour).Milliseconds(),
		LastQuiet: &query.QuietVersion{Version: "sha-732a458", RanMS: (73 * time.Hour).Milliseconds()},
	}
}

// about finds that cause for any alert.
func about(c *query.Cause) func(context.Context, string) (*query.EventReport, error) {
	return func(context.Context, string) (*query.EventReport, error) {
		return &query.EventReport{Event: firingAlert(), Cause: c}, nil
	}
}

func TestSlackNamesTheCause(t *testing.T) {
	failed, noEnv, nothing := knownCause(), knownCause(), &query.Cause{WindowMS: (2 * time.Hour).Milliseconds()}
	failed.Event.Status, failed.Event.Service, failed.Event.Actor = model.StatusFailed, "web", ""
	failed.Event.Title, failed.Event.URL = "deploy <web>", "https://ci.acme.dev/9"
	failed.Others, failed.LastQuiet = 1, nil
	named, byHand, chart := knownCause(), knownCause(), knownCause()
	named.Event.Title, named.Event.Actor, named.Others, named.LastQuiet = "Kustomization prod/api: Deployment api configured", "flux", 0, nil
	named.Event.Source, named.Brought = model.SourceFlux, 3
	named.Event.Deployed = &model.Deployed{Version: "102-3daa59b", Number: "#4", Title: "Cache prices", Author: "bob", URL: "https://github.com/acme/api/pull/4"}
	*byHand, *chart = *named, *named
	e := *named.Event
	e.Kind, e.Actor, byHand.Event, byHand.Brought = model.KindRollback, "dave", &e, 0
	u := *named.Event
	u.Deployed, chart.Event = &model.Deployed{Version: "614e25f"}, &u
	const first = "• *[prod]* alert api *firing* — <https://alerts.acme.dev/1|HighErrorRate firing on api (prod)>"

	tests := []struct {
		name   string
		cause  *query.Cause
		alert  func(*model.Event)
		portal string
		want   []string
	}{
		{"a deploy", knownCause(), nil, "https://wtc.acme.dev/", []string{
			first,
			"> *Likely cause:* deploy api to prod (sha-7a72708) by alice, 12 min before · same environment, same service",
			"> 2 other changes in that time",
			"> *Last version without alerts:* sha-732a458, ran 3 days",
			"> <https://wtc.acme.dev/timeline?alert=01ALERT|Investigate>",
		}},
		{"a deploy by Flux", named, nil, "", []string{
			first,
			"> *Likely cause:* deploy api 102-3daa59b, <https://github.com/acme/api/pull/4|Cache prices (#4 by bob)> and 2 more, 12 min before · same environment, same service",
		}},
		{"a rollback by hand", byHand, nil, "", []string{
			first,
			"> *Likely cause:* rollback api 102-3daa59b by dave, <https://github.com/acme/api/pull/4|back to Cache prices (#4 by bob)>, 12 min before · same environment, same service",
		}},
		{"a deploy of an unknown change", chart, nil, "", []string{
			first,
			"> *Likely cause:* deploy api 614e25f, Kustomization prod/api: Deployment api configured, 12 min before · same environment, same service",
		}},
		{"a failed deploy of something else", failed, nil, "", []string{
			first,
			"> *Likely cause:* <https://ci.acme.dev/9|deploy &lt;web&gt;>, failed 12 min before · same environment",
			"> 1 other change in that time",
		}},
		{"nothing changed", nothing, nil, "", []string{first, "> No change to prod in the 2 h before."}},
		{"nothing changed, environment unknown", nothing, func(e *model.Event) { e.Env = "" }, "", []string{
			"• *[(unmapped)]* alert api *firing* — <https://alerts.acme.dev/1|HighErrorRate firing on api (prod)>",
			"> No change to api in the 2 h before.",
		}},
		{"environment unknown", noEnv, func(e *model.Event) { e.Env = "" }, "", []string{
			"• *[(unmapped)]* alert api *firing* — <https://alerts.acme.dev/1|HighErrorRate firing on api (prod)>",
			"> *Likely cause:* deploy api to prod (sha-7a72708) by alice, 12 min before · same service",
			"> 2 other changes in that time",
			"> *Last version without alerts:* sha-732a458, ran 3 days",
		}},
		{"not looked up", nil, nil, "", []string{first}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := firingAlert()
			if tt.alert != nil {
				tt.alert(&ev)
			}
			got := slackText(delivery{ev: ev, report: &query.EventReport{Event: ev, Cause: tt.cause}, investigate: investigateURL(tt.portal, ev)})
			if want := strings.Join(tt.want, "\n"); got != want {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// received starts a sink and returns the bodies it gets.
func received(t *testing.T) (url string, bodies <-chan []byte) {
	t.Helper()
	got := make(chan []byte, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- body
	}))
	t.Cleanup(srv.Close)
	return srv.URL, got
}

func deliverOne(t *testing.T, d *Dispatcher, bodies <-chan []byte, ev model.Event) []byte {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go d.Run(ctx)
	d.Enqueue(ev, false)
	select {
	case body := <-bodies:
		return body
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was delivered")
		return nil
	}
}

func TestWebhookCarriesTheCause(t *testing.T) {
	url, bodies := received(t)
	d := testDispatcher(t, SinkWebhook, url)
	d.Explain(about(knownCause()), "https://wtc.acme.dev")
	var p WebhookPayload
	if err := json.Unmarshal(deliverOne(t, d, bodies, firingAlert()), &p); err != nil {
		t.Fatal(err)
	}
	if p.Cause == nil || p.Cause.Event.ID != "01DEPLOY" || p.Cause.LastQuiet.Version != "sha-732a458" {
		t.Errorf("cause = %+v", p.Cause)
	}
	if p.InvestigateURL != "https://wtc.acme.dev/timeline?alert=01ALERT" {
		t.Errorf("investigate_url = %q", p.InvestigateURL)
	}
}

func TestGrafanaCarriesTheCause(t *testing.T) {
	url, bodies := received(t)
	d := testDispatcher(t, SinkGrafana, url)
	c := knownCause()
	c.Event.Title = "deploy <api>"
	d.Explain(about(c), "")
	var a grafanaAnnotation
	if err := json.Unmarshal(deliverOne(t, d, bodies, firingAlert()), &a); err != nil {
		t.Fatal(err)
	}
	if want := "<br/>Likely cause: deploy &lt;api&gt; by alice, 12 min before · same environment, same service"; !strings.HasSuffix(a.Text, want) {
		t.Errorf("text %q, want it to end in %q", a.Text, want)
	}
}

func TestOnlyFiringAlertsAreExplained(t *testing.T) {
	resolved, deploy := firingAlert(), firingAlert()
	resolved.Status, deploy.Kind = model.StatusSucceeded, model.KindDeploy
	deploy.Status = model.StatusSucceeded
	for _, ev := range []model.Event{resolved, deploy} {
		url, bodies := received(t)
		d := testDispatcher(t, SinkWebhook, url)
		d.Explain(about(knownCause()), "https://wtc.acme.dev")
		if body := string(deliverOne(t, d, bodies, ev)); strings.Contains(body, "cause") || strings.Contains(body, "investigate") {
			t.Errorf("%s %s: %s", ev.Kind, ev.Status, body)
		}
	}
}

func TestAlertGoesOutWhenTheLookupFails(t *testing.T) {
	url, bodies := received(t)
	d := testDispatcher(t, SinkSlack, url)
	d.Explain(func(context.Context, string) (*query.EventReport, error) { return nil, errors.New("database is gone") }, "")
	if body := string(deliverOne(t, d, bodies, firingAlert())); !strings.Contains(body, "HighErrorRate") || strings.Contains(body, "cause") {
		t.Errorf("body %s", body)
	}
}
