package notify

import (
	"fmt"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
)

// maxReason is how much of an error message goes into a chat message.
const maxReason = 300

func failureLines(dl delivery) []string {
	r := dl.report
	if r == nil || !dl.ev.Status.Broken() {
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
