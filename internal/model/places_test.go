package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEventEverywhere(t *testing.T) {
	e := Event{Env: "staging", Service: "api", Places: []Place{{Env: "staging", Service: "api"}, {Env: "prod", Service: "api"}, {Service: "web"}}}
	if got := strings.Join(e.Envs(), " "); got != "staging prod" {
		t.Errorf("envs = %q", got)
	}
	if got := strings.Join(e.Services(), " "); got != "api web" {
		t.Errorf("services = %q", got)
	}
	if got := e.Everywhere(); len(got) != 4 || got[0] != (Place{Env: "staging", Service: "api"}) {
		t.Errorf("everywhere = %+v", got)
	}
	if one := (&Event{}); len(one.Envs()) != 0 || len(one.Everywhere()) != 1 {
		t.Errorf("an unmapped event is in %v", one.Everywhere())
	}
	for in, want := range map[string]string{"": "", "a": "a", "a b c": "a, b, c", "a b c d e": "a, b, c +2"} {
		if got := Names(strings.Fields(in)); got != want {
			t.Errorf("Names(%s) = %q, want %q", in, got, want)
		}
	}
	if b, _ := json.Marshal(Event{}); strings.Contains(string(b), "places") {
		t.Error("places take room in every event")
	}
}
