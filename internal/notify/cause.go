package notify

import (
	"cmp"
	"context"
	"fmt"
	"html"
	"net/url"
	"slices"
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

// brought is how many changes a deploy brought, 0 if that isn't known.
func (dl delivery) brought() int {
	if dl.report == nil || dl.report.Brought == nil || dl.report.Brought.Back {
		return 0
	}
	return dl.report.Brought.Total
}

// markup is how a sink writes text.
type markup struct {
	escape func(string) string
	link   func(url, text string) string // both are escaped
}

var (
	mrkdwn = markup{slackEscape, func(url, text string) string { return fmt.Sprintf("<%s|%s>", url, text) }}
	plain  = markup{html.EscapeString, func(_, text string) string { return text }}
)

// subject is what happened to what: "deploy api 103-d129238 by dave".
func (m markup) subject(ev model.Event) string {
	words := []string{string(ev.Kind), cmp.Or(model.Names(ev.Services()), ev.Repo)}
	if ev.Deployed != nil {
		words = append(words, ev.Deployed.Version)
	}
	if ev.Actor != "" && ev.Actor != string(ev.Source) {
		words = append(words, "by "+ev.Actor)
	}
	return m.escape(strings.Join(slices.DeleteFunc(words, func(w string) bool { return w == "" }), " "))
}

// headline names what a deploy brought, which can be several changes, or else is the title.
func (m markup) headline(ev model.Event, brought int) string {
	text := m.escape(ev.Headline())
	if url := ev.Link(); url != "" {
		text = m.link(url, text)
	}
	if ev.Deployed != nil && ev.Deployed.Title != "" && brought > 1 {
		text += fmt.Sprintf(" and %d more", brought-1)
	}
	return text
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

// causeLine says in one line what probably set the alert off.
func (m markup) causeLine(alert model.Event, c *query.Cause) string {
	e := c.Event
	what := m.headline(*e, c.Brought)
	if e.Deployed != nil {
		what = m.subject(*e) + ", " + what
	} else if e.Actor != "" {
		what += " by " + m.escape(e.Actor)
	}
	when := model.Span(alert.Began().Sub(e.TS)) + " before"
	if e.Status == model.StatusFailed || e.Status == model.StatusDegraded {
		when = string(e.Status) + " " + when
	}
	var why []string
	if slices.Contains(e.Envs(), alert.Env) {
		why = append(why, "same environment")
	}
	if slices.Contains(e.Services(), alert.Service) {
		why = append(why, "same service")
	}
	return fmt.Sprintf("%s, %s · %s", what, when, strings.Join(why, ", "))
}

// slackText is an event's line, followed by quoted lines on why something failed or where
// an alert came from.
func slackText(dl delivery) string {
	env := cmp.Or(model.Names(dl.ev.Envs()), "(unmapped)")
	first := fmt.Sprintf("• *[%s]* %s *%s* — %s", slackEscape(env), mrkdwn.subject(dl.ev), verdict(dl.ev), mrkdwn.headline(dl.ev, dl.brought()))
	lines := append([]string{first}, failureLines(dl)...)
	if c := dl.cause(); c != nil && c.Event == nil {
		lines = append(lines, slackEscape(c.NoneFor(dl.ev)))
	} else if c != nil {
		lines = append(lines, "*Likely cause:* "+mrkdwn.causeLine(dl.ev, c))
		switch {
		case c.Others == 1:
			lines = append(lines, "1 other change in that time")
		case c.Others > 1:
			lines = append(lines, fmt.Sprintf("%d other changes in that time", c.Others))
		}
		if q := c.LastQuiet; q != nil {
			lines = append(lines, fmt.Sprintf("*Last version without alerts:* %s, ran %s",
				slackEscape(q.Version), model.Span(time.Duration(q.RanMS)*time.Millisecond)))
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
		return "<br/>" + html.EscapeString(c.NoneFor(dl.ev))
	default:
		return "<br/>Likely cause: " + plain.causeLine(dl.ev, c)
	}
}
