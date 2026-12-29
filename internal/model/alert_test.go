package model

import (
	"testing"
	"time"
)

func TestEndByHand(t *testing.T) {
	began := time.Date(2026, 7, 20, 9, 0, 0, 0, time.UTC)
	alert := func() Event {
		return Event{Kind: KindAlert, Status: StatusStarted, TS: began, Payload: `{"runbook":"disk"}`}
	}

	e := alert()
	if _, ok := e.EndedByHand(); ok {
		t.Error("nobody ended it yet")
	}
	e.EndByHand("ana", time.Time{})
	if by, ok := e.EndedByHand(); !ok || by != "ana" || e.Status != StatusSucceeded || !e.TS.Equal(began) || e.DurationMS != nil {
		t.Errorf("at an unknown time: %q %v %+v", by, ok, e)
	}
	if want := `{"ended_by_hand":"ana","runbook":"disk"}`; e.Payload != want {
		t.Errorf("payload %s, want %s", e.Payload, want)
	}

	e = alert()
	e.EndByHand("", began.Add(40*time.Minute))
	if by, ok := e.EndedByHand(); !ok || by != "" || !e.Began().Equal(began) || *e.DurationMS != 40*60_000 {
		t.Errorf("at a known time: %q %v %+v", by, ok, e)
	}

	e.ReportedAs(&Event{Status: StatusStarted, TS: began})
	if want := `{"runbook":"disk"}`; e.Status != StatusStarted || !e.TS.Equal(began) || e.DurationMS != nil || e.Payload != want {
		t.Errorf("its source says that it fires: %+v", e)
	}

	for _, e := range []Event{{Kind: KindManual, Payload: `{"ended_by_hand":"ana"}`}, {Kind: KindAlert, Payload: `[]`}, {Kind: KindAlert}} {
		if _, ok := e.EndedByHand(); ok {
			t.Errorf("%+v wasn't", e)
		}
	}
}
