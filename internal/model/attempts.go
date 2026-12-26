package model

import (
	"encoding/json"
	"time"
)

// Attempts say how often a deploy was tried, if more than once: Flux repeats a Helm
// action until it works. The deploy's own time is that of the first.
type Attempts struct {
	Times       int       `json:"attempts"`
	Last        time.Time `json:"last_attempt"`
	LastMessage string    `json:"last_message"` // of the source, if it isn't the same as at first
}

// Attempts reads them from the payload. Times is 0 for a deploy that was tried once.
func (e *Event) Attempts() Attempts {
	var a Attempts
	if json.Unmarshal([]byte(e.Payload), &a) != nil {
		return Attempts{} // not a payload of ours
	}
	return a
}
