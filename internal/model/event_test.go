package model

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func validEvent() *Event {
	return &Event{
		ID:         NewID(),
		TS:         time.Now().UTC(),
		IngestedAt: time.Now().UTC(),
		Source:     SourceGeneric,
		Kind:       KindManual,
		Status:     StatusUnknown,
		Title:      "test event",
		DedupKey:   "test:1",
	}
}

func TestEventValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Event)
		wantErr string
	}{
		{"valid", func(e *Event) {}, ""},
		{"missing id", func(e *Event) { e.ID = "" }, "id is required"},
		{"missing ts", func(e *Event) { e.TS = time.Time{} }, "ts is required"},
		{"missing ingested_at", func(e *Event) { e.IngestedAt = time.Time{} }, "ingested_at is required"},
		{"missing title", func(e *Event) { e.Title = "" }, "title is required"},
		{"missing dedup_key", func(e *Event) { e.DedupKey = "" }, "dedup_key is required"},
		{"longest names", func(e *Event) { e.Service, e.DedupKey = strings.Repeat("é", 512), strings.Repeat("é", 768) }, ""},
		{"long service", func(e *Event) { e.Service = strings.Repeat("x", 513) }, "service has 513 characters"},
		{"long ref", func(e *Event) { e.Ref = strings.Repeat("x", 2000) }, "ref has 2000 characters"},
		{"long dedup_key", func(e *Event) { e.DedupKey = strings.Repeat("x", 769) }, "dedup_key has 769 characters"},
		{"bad source", func(e *Event) { e.Source = "bitbucket" }, "invalid source"},
		{"bad kind", func(e *Event) { e.Kind = "release" }, "invalid kind"},
		{"bad status", func(e *Event) { e.Status = "done" }, "invalid status"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := validEvent()
			tt.mutate(ev)
			err := ev.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Validate() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestEventReverts(t *testing.T) {
	for title, want := range map[string]bool{
		`PR #12 merged: Revert "faster checkout"`: true, `MR !7 merged: revert: faster checkout`: true, `Revert "x" (#3)`: true,
		"PR #12 merged: feat: revert button": false, "PR #12 merged: faster checkout": false, "": false,
	} {
		if e := (Event{Kind: KindMerge, Title: title}); e.Reverts() != want {
			t.Errorf("%q: %v, want %v", title, !want, want)
		}
	}
	if e := (Event{Kind: KindDeploy, Title: `Revert "faster checkout"`}); e.Reverts() {
		t.Error("only a merge reverts")
	}
}

func TestEventArtifacts(t *testing.T) {
	for payload, want := range map[string]int{
		`{"artifacts":["acme/api:1","acme/web:1"]}`: 2, `{"artifacts":3}`: 0, `{}`: 0, "": 0, "not json": 0,
	} {
		if e := (Event{Payload: payload}); len(e.Artifacts()) != want {
			t.Errorf("%s: %q, want %d", payload, e.Artifacts(), want)
		}
	}
}

func TestStatusRank(t *testing.T) {
	if StatusRank(StatusUnknown) >= StatusRank(StatusStarted) {
		t.Fatal("unknown must rank below started")
	}
	if StatusRank(StatusStarted) >= StatusRank(StatusSucceeded) {
		t.Fatal("started must rank below succeeded")
	}
	if StatusRank(StatusSucceeded) != StatusRank(StatusFailed) {
		t.Fatal("succeeded and failed must rank equal (both terminal)")
	}
}

func TestTSRoundTripAndSortability(t *testing.T) {
	t1 := time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(500 * time.Millisecond)

	s1, s2 := FormatTS(t1), FormatTS(t2)
	if s1 >= s2 {
		t.Fatalf("formatted timestamps must sort lexicographically: %q !< %q", s1, s2)
	}

	got, err := ParseTS(s2)
	if err != nil {
		t.Fatalf("ParseTS: %v", err)
	}
	if !got.Equal(t2) {
		t.Fatalf("round-trip mismatch: got %v want %v", got, t2)
	}
}

func TestNewIDUnique(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id := NewID()
		if len(id) != 26 {
			t.Fatalf("ULID length = %d, want 26", len(id))
		}
		if seen[id] {
			t.Fatalf("duplicate ULID %s", id)
		}
		seen[id] = true
	}
}

func TestJoinMerges(t *testing.T) {
	merge := func(id, actor string, deploys ...string) Event {
		return Event{ID: id, Kind: KindMerge, Actor: actor, Deploys: deploys}
	}
	deploy := func(id, actor string) Event { return Event{ID: id, Kind: KindDeploy, Actor: actor} }
	list := []Event{
		deploy("d2", ""), merge("done", "bob", "d2"), merge("partly", "zoe", "d2", "d9"), merge("open", "zoe"),
		deploy("d1", "carol"), merge("older", "bob", "d1"),
	}
	var got []string
	for _, e := range JoinMerges(list) {
		got = append(got, strings.TrimSpace(e.ID+" "+e.Actor))
	}
	// Another deploy can be in an environment that nobody asked for.
	if want := []string{"d2 bob", "open zoe", "d1 carol"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if len(list) != 6 || list[0].Actor != "" || list[1].ID != "done" {
		t.Error("the list itself must stay as it was")
	}
}
