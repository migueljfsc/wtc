package notify

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

// explainTimeout bounds the search for a cause: a late alert is worse than one
// that names no cause.
const explainTimeout = 5 * time.Second

// Explain makes notifications say what find knows about their event: what a deploy
// brought, why something failed, and the likely cause of a firing alert. With portalURL,
// alerts link to the portal, too. Call it before Run.
func (d *Dispatcher) Explain(find func(ctx context.Context, eventID string) (*query.EventReport, error), portalURL string) {
	d.find, d.portalURL = find, portalURL
}

// WaitForNames makes messages about deploys wait up to that long for the change that they
// brought. A poller can report it after Flux has deployed it. Call it before Run.
func (d *Dispatcher) WaitForNames(patience time.Duration) { d.patience = patience }

// tooEarly reports whether it is worth waiting before sending. Failures are urgent, and a
// webhook can start something that shouldn't wait for a name.
func (d *Dispatcher) tooEarly(dl delivery) bool {
	return dl.ev.Status == model.StatusSucceeded && dl.ev.Deployed != nil && dl.ev.Deployed.Unknown &&
		dl.sub.sink.Type != SinkWebhook && time.Since(dl.since) < d.patience
}

func firing(ev model.Event) bool {
	return ev.Kind == model.KindAlert && ev.Status != model.StatusSucceeded
}

// explain adds what is known about its event to a delivery.
func (d *Dispatcher) explain(ctx context.Context, dl *delivery) {
	if firing(dl.ev) {
		dl.investigate = investigateURL(d.portalURL, dl.ev)
	}
	if d.find == nil || dl.overdue != nil || !firing(dl.ev) && !dl.ev.Status.Broken() && !dl.ev.Kind.Deploys() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, explainTimeout)
	defer cancel()
	report, err := d.find(ctx, dl.ev.ID)
	if err != nil {
		d.log.Warn("notify: lookup failed, sending the event as it is", "event", dl.ev.ID, "error", err)
		return
	}
	dl.report, dl.ev.Deployed = report, report.Event.Deployed
}

// cause is what is known of where a firing alert came from.
func (dl delivery) cause() *query.Cause {
	if dl.report == nil || !firing(dl.ev) {
		return nil
	}
	return dl.report.Cause
}

// repaired is the failure that a deploy ended, nil if there was none.
func (dl delivery) repaired() *model.Event {
	if dl.report == nil {
		return nil
	}
	return dl.report.Repaired
}

// brought is how many changes a deploy brought, 0 if that isn't known.
func (dl delivery) brought() int {
	if dl.report == nil || dl.report.Brought == nil || dl.report.Brought.Back {
		return 0
	}
	return dl.report.Brought.Total
}

// verdict is an event's status, in the words that people use for an alert.
func verdict(ev model.Event) string {
	switch {
	case firing(ev):
		return "firing"
	case ev.Kind == model.KindAlert:
		return "resolved"
	}
	return string(ev.Status)
}

func investigateURL(portal string, alert model.Event) string {
	if portal == "" {
		return ""
	}
	return strings.TrimRight(portal, "/") + "/timeline?alert=" + url.QueryEscape(alert.ID)
}

// slackText is an event's line, followed by quoted lines on why something failed or where
// an alert came from.
func slackText(dl delivery) string {
	env := cmp.Or(model.Names(dl.ev.Envs()), "(unmapped)")
	when := ""
	if late := dl.since.Sub(dl.ev.TS); late > time.Hour && !firing(dl.ev) {
		when = ", " + model.Span(late) + " ago"
	}
	first := fmt.Sprintf("• *[%s]* %s *%s*%s — %s", query.Slack.Escape(env), query.Slack.Subject(dl.ev), verdict(dl.ev), when, query.Slack.Headline(dl.ev, dl.brought()))
	lines := append([]string{first}, failureLines(dl)...)
	if f := dl.repaired(); f != nil {
		lines = append(lines, "*Works again*, it was broken for "+model.Span(dl.ev.TS.Sub(f.TS)))
	}
	if c := dl.cause(); c != nil && c.Event == nil {
		lines = append(lines, query.Slack.Escape(c.NoneFor(dl.ev)))
	} else if c != nil {
		lines = append(lines, "*Likely cause:* "+query.Slack.CauseLine(dl.ev, c))
		switch {
		case c.Others == 1:
			lines = append(lines, "1 other change in that time")
		case c.Others > 1:
			lines = append(lines, fmt.Sprintf("%d other changes in that time", c.Others))
		}
		if q := c.LastQuiet; q != nil {
			lines = append(lines, fmt.Sprintf("*Last version without alerts:* %s, ran %s",
				query.Slack.Escape(q.Version), model.Span(time.Duration(q.RanMS)*time.Millisecond)))
		}
	}
	if dl.investigate != "" {
		lines = append(lines, fmt.Sprintf("<%s|Investigate>", dl.investigate))
	}
	return strings.Join(lines, "\n> ")
}

func grafanaCause(dl delivery) string {
	switch c := dl.cause(); {
	case c == nil:
		return ""
	case c.Event == nil:
		return "<br/>" + query.HTML.Escape(c.NoneFor(dl.ev))
	default:
		return "<br/>Likely cause: " + query.HTML.CauseLine(dl.ev, c)
	}
}
