package notify

import (
	"fmt"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

// maxReason is how much of an error message goes into a chat message.
const maxReason = 300

func failureLines(dl delivery) []string {
	r := dl.report
	if r == nil || !dl.ev.Status.Broken() {
		return nil
	}
	var lines []string
	if reason := query.Slack.Reason(r.Reason, maxReason); reason != "" && !dl.sub.sink.OmitReason {
		lines = append(lines, "*Why:* "+reason)
	}
	if r.Previous != nil && r.Brought != nil && r.Brought.Current != "" {
		lines = append(lines, fmt.Sprintf("*Last one that worked:* %s, %s before",
			query.Slack.Escape(r.Brought.Current), model.Span(r.Event.TS.Sub(r.Previous.TS))))
	}
	return lines
}
