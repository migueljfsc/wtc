package notify

import (
	"context"
	"fmt"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

// maxReason is how much of an error message goes into a chat message.
const maxReason = 300

// ExplainFailures makes Slack messages about failed events say why, and which
// version worked before, looked up with find. Call it before Run.
func (d *Dispatcher) ExplainFailures(find func(ctx context.Context, eventID string) (*query.EventReport, error)) {
	d.findFailure = find
}

func (d *Dispatcher) explainFailure(ctx context.Context, dl *delivery) {
	if d.findFailure == nil || dl.sub.sink.Type != SinkSlack {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, explainTimeout)
	defer cancel()
	report, err := d.findFailure(ctx, dl.ev.ID)
	if err != nil {
		d.log.Warn("notify: no reason looked up, sending the failure without", "event", dl.ev.ID, "error", err)
		return
	}
	dl.failure = report
}

func failureLines(dl delivery) []string {
	r := dl.failure
	if r == nil {
		return nil
	}
	var lines []string
	if reason := onOneLine(r.Reason, maxReason); reason != "" && !dl.sub.sink.OmitReason {
		lines = append(lines, "*Why:* "+slackEscape(reason))
	}
	if r.Previous != nil && r.Brought != nil && r.Brought.Current != "" {
		lines = append(lines, fmt.Sprintf("*Last one that worked:* %s, %s before",
			slackEscape(r.Brought.Current), model.Span(r.Event.TS.Sub(r.Previous.TS))))
	}
	return lines
}

// onOneLine joins the lines of s and cuts it to at most limit characters.
func onOneLine(s string, limit int) string {
	line := []rune(strings.Join(strings.Fields(s), " "))
	if len(line) > limit {
		return string(line[:limit-1]) + "…"
	}
	return string(line)
}
