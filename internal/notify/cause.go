package notify

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

// explainTimeout bounds the search for a cause: a late alert is worse than one
// that names no cause.
const explainTimeout = 5 * time.Second

// ExplainAlerts makes notifications about firing alerts name their likely cause,
// found with find. With portalURL they link to the alert in the portal, too. Call
// it before Run.
func (d *Dispatcher) ExplainAlerts(find func(context.Context, model.Event) (*query.Cause, error), portalURL string) {
	d.findCause, d.portalURL = find, portalURL
}

// explain adds what is known about a firing alert to its delivery.
func (d *Dispatcher) explain(ctx context.Context, dl *delivery) {
	if dl.ev.Kind != model.KindAlert || dl.ev.Status == model.StatusSucceeded {
		return
	}
	dl.investigate = investigateURL(d.portalURL, dl.ev)
	if d.findCause == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, explainTimeout)
	defer cancel()
	cause, err := d.findCause(ctx, dl.ev)
	if err != nil {
		d.log.Warn("notify: no cause looked up, sending the alert without", "event", dl.ev.ID, "error", err)
		return
	}
	dl.cause = cause
}

func investigateURL(portal string, alert model.Event) string {
	if portal == "" {
		return ""
	}
	return strings.TrimRight(portal, "/") + "/timeline?alert=" + url.QueryEscape(alert.ID)
}

// causeLine says in one line what probably set the alert off. title is the
// change's title as the sink writes it.
func causeLine(alert model.Event, c *query.Cause, title string, escape func(string) string) string {
	e := c.Event
	if e.Actor != "" {
		title += " by " + escape(e.Actor)
	}
	when := span(alert.Began().Sub(e.TS)) + " before"
	if e.Status == model.StatusFailed || e.Status == model.StatusDegraded {
		when = string(e.Status) + " " + when
	}
	var why []string
	if alert.Env != "" && e.Env == alert.Env {
		why = append(why, "same environment")
	}
	if alert.Service != "" && e.Service == alert.Service {
		why = append(why, "same service")
	}
	return fmt.Sprintf("%s, %s · %s", title, when, strings.Join(why, ", "))
}

func noCauseLine(alert model.Event, c *query.Cause, escape func(string) string) string {
	where := alert.Env
	if where == "" {
		where = alert.Service
	}
	return fmt.Sprintf("No change to %s in the %s before.", escape(where), span(time.Duration(c.WindowMS)*time.Millisecond))
}

// slackText is an event's line, followed for an explained alert by quoted lines
// on where it came from.
func slackText(dl delivery) string {
	lines := []string{eventSlackText(dl.ev, dl.transitioned)}
	if c := dl.cause; c != nil && c.Event == nil {
		lines = append(lines, noCauseLine(dl.ev, c, slackEscape))
	} else if c != nil {
		title := slackEscape(c.Event.Title)
		if c.Event.URL != "" {
			title = fmt.Sprintf("<%s|%s>", c.Event.URL, title)
		}
		lines = append(lines, "*Likely cause:* "+causeLine(dl.ev, c, title, slackEscape))
		switch {
		case c.Others == 1:
			lines = append(lines, "1 other change in that time")
		case c.Others > 1:
			lines = append(lines, fmt.Sprintf("%d other changes in that time", c.Others))
		}
		if q := c.LastQuiet; q != nil {
			lines = append(lines, fmt.Sprintf("*Last version without alerts:* %s, ran %s",
				slackEscape(q.Version), span(time.Duration(q.RanMS)*time.Millisecond)))
		}
	}
	if dl.investigate != "" {
		lines = append(lines, fmt.Sprintf("<%s|Investigate>", dl.investigate))
	}
	return strings.Join(lines, "\n> ")
}

func grafanaCause(dl delivery) string {
	switch c := dl.cause; {
	case c == nil:
		return ""
	case c.Event == nil:
		return "<br/>" + noCauseLine(dl.ev, c, html.EscapeString)
	default:
		return "<br/>Likely cause: " + causeLine(dl.ev, c, html.EscapeString(c.Event.Title), html.EscapeString)
	}
}

// span writes a duration the way people say it.
func span(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d min", d/time.Minute)
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", d/time.Hour)
	default:
		return fmt.Sprintf("%d days", d/(24*time.Hour))
	}
}
