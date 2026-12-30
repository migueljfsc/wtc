package notify

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

// kindOverdue in a subscription's match asks for overdue things. No event has it.
const kindOverdue = "overdue"

// OverduePayload is what a webhook subscribed to overdue things gets.
type OverduePayload struct {
	Notification string            `json:"notification"`
	Overdue      query.OverdueItem `json:"overdue"`
	PortalURL    string            `json:"portal_url,omitempty"` // when server.portal_url is set
}

// WantOverdue reports whether any subscription asks for overdue things.
func (c *Compiled) WantOverdue() bool {
	return c != nil && slices.ContainsFunc(c.subs, func(s compiledSub) bool { return s.overdue })
}

// EnqueueOverdue queues a message about one overdue thing to every subscription that
// asks for them and matches it. Like Enqueue, it never blocks.
func (d *Dispatcher) EnqueueOverdue(i query.OverdueItem) {
	ev := model.Event{Kind: kindOverdue, Env: i.Env, Service: i.Service, Repo: i.Repo, Owner: i.Owner, Places: i.Places}
	for n := range d.subs.subs {
		if sub := &d.subs.subs[n]; sub.overdue && sub.matches(ev) {
			d.queueUp(delivery{sub: sub, overdue: &i})
		}
	}
}

func (d *Dispatcher) sendOverdue(ctx context.Context, dl delivery) error {
	portal := overdueURL(d.portalURL, *dl.overdue)
	if dl.sub.sink.Type == SinkSlack {
		return Slack(ctx, dl.sub.sink.URL, overdueSlackText(*dl.overdue, portal, !dl.sub.sink.OmitReason))
	}
	item := *dl.overdue
	item.Reason = "" // as for failures
	return d.postWebhook(ctx, dl, OverduePayload{Notification: dl.sub.name, Overdue: item, PortalURL: portal})
}

// overdueURL opens the change on the board, or the board when it's about no change.
func overdueURL(portal string, i query.OverdueItem) string {
	if portal == "" {
		return ""
	}
	portal = strings.TrimRight(portal, "/") + "/"
	if i.Ref != "" {
		portal += "?change=" + url.QueryEscape(i.Ref)
	}
	return portal
}

func overdueSlackText(i query.OverdueItem, portal string, reasons bool) string {
	lines := []string{"• " + query.Slack.Overdue(i), query.Slack.Escape(i.Detail)}
	if i.Note != "" {
		lines = append(lines, query.Slack.Escape(i.Note))
	}
	if reason := query.Slack.Reason(i.Reason, maxReason); reason != "" && reasons {
		lines = append(lines, "*Why:* "+reason)
	}
	if portal != "" {
		lines = append(lines, fmt.Sprintf("<%s|Open in wtc>", portal))
	}
	return strings.Join(lines, "\n> ")
}
