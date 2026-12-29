package model

import (
	"encoding/json"
	"time"
)

// EndByHand ends an alert because somebody says that it is over, after its source reported
// no end. A zero at means that nobody knows when that was: then the event stays where the
// alert began, and has no duration.
func (e *Event) EndByHand(by string, at time.Time) {
	e.Status = StatusSucceeded
	if !at.IsZero() {
		lasted := at.Sub(e.TS).Milliseconds()
		e.TS, e.DurationMS = at.UTC(), &lasted
	}
	e.editPayload(func(p map[string]any) { p["ended_by_hand"] = by })
}

// ReportedAs replaces somebody's word that the alert is over with what its source says.
func (e *Event) ReportedAs(said *Event) {
	e.TS, e.Status, e.DurationMS = said.TS, said.Status, said.DurationMS
	e.editPayload(func(p map[string]any) { delete(p, "ended_by_hand") })
}

// EndedByHand reports whether somebody ended an alert, and who if that is known.
func (e *Event) EndedByHand() (by string, ok bool) {
	var said struct {
		By *string `json:"ended_by_hand"`
	}
	if e.Kind != KindAlert || json.Unmarshal([]byte(e.Payload), &said) != nil || said.By == nil {
		return "", false
	}
	return *said.By, true
}
