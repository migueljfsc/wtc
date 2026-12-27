package model

import (
	"encoding/json"
	"fmt"
	"regexp"
	"time"
)

// Attempts say how often something was tried, if more than once: Flux repeats a Helm
// action until it works, and Kubernetes a migration. The entry's own time is that of the
// first.
type Attempts struct {
	Times       int       `json:"attempts"`
	Last        time.Time `json:"last_attempt"`
	LastMessage string    `json:"last_message"` // of the source, if it isn't the same as at first
}

// Attempts reads them from the payload. Times is 0 for what was tried once.
func (e *Event) Attempts() Attempts {
	var a Attempts
	if json.Unmarshal([]byte(e.Payload), &a) != nil {
		return Attempts{} // not a payload of ours
	}
	return a
}

// timesInTitle is what CountAttempt adds.
var timesInTitle = regexp.MustCompile(`, \d+ times$`)

// TitleOnce is the title without how often it was tried.
func (e *Event) TitleOnce() string { return timesInTitle.ReplaceAllString(e.Title, "") }

// CountAttempt counts another attempt on the entry of the first. That one's reason stays:
// what follows can be a consequence. message is the reason of this one, if it is another.
func (e *Event) CountAttempt(at time.Time, message string) {
	before := e.Attempts()
	times := max(before.Times, 1) + 1
	e.Title = fmt.Sprintf("%s, %d times", e.TitleOnce(), times)
	e.editPayload(func(p map[string]any) {
		p["attempts"] = times
		if at.Before(before.Last) {
			return // it was reported late
		}
		p["last_attempt"] = at.UTC().Format(time.RFC3339)
		delete(p, "last_message")
		if message != "" {
			p["last_message"] = message
		}
	})
}

// ForgetAttempts makes an entry one that was tried once.
func (e *Event) ForgetAttempts() {
	e.Title = e.TitleOnce()
	e.editPayload(func(p map[string]any) {
		delete(p, "attempts")
		delete(p, "last_attempt")
		delete(p, "last_message")
	})
}

func (e *Event) editPayload(change func(map[string]any)) {
	p := map[string]any{}
	_ = json.Unmarshal([]byte(e.Payload), &p)
	change(p)
	if b, err := json.Marshal(p); err == nil { // it came from JSON
		e.Payload = string(b)
	}
}
