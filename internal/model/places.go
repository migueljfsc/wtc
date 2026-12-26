package model

import (
	"fmt"
	"strings"
)

// Place is somewhere that a change reaches: the parts of an event that filters look
// at together. An empty field means unknown.
type Place struct {
	Env     string `json:"env,omitempty"`
	Cluster string `json:"cluster,omitempty"`
	Service string `json:"service,omitempty"`
	Owner   string `json:"owner,omitempty"`
}

// Within reports whether q says everything that p does.
func (p Place) Within(q Place) bool {
	in := func(a, b string) bool { return a == "" || a == b }
	return in(p.Env, q.Env) && in(p.Cluster, q.Cluster) && in(p.Service, q.Service) && in(p.Owner, q.Owner)
}

// Place is the event's own place.
func (e *Event) Place() Place {
	return Place{Env: e.Env, Cluster: e.Cluster, Service: e.Service, Owner: e.Owner}
}

// Everywhere lists the event's own place and then its Places, which can repeat it.
func (e *Event) Everywhere() []Place { return append([]Place{e.Place()}, e.Places...) }

// Envs lists the environments that the event changes, its own first.
func (e *Event) Envs() []string { return e.names(func(p Place) string { return p.Env }) }

// Services lists the services that the event changes, its own first.
func (e *Event) Services() []string { return e.names(func(p Place) string { return p.Service }) }

func (e *Event) names(of func(Place) string) []string {
	var out []string
	seen := map[string]bool{"": true}
	for _, p := range e.Everywhere() {
		if n := of(p); !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// maxNames is how many names fit in a line about one event.
const maxNames = 3

// Names writes a list for people, cut short if it is long.
func Names(names []string) string {
	if more := len(names) - maxNames; more > 0 {
		return fmt.Sprintf("%s +%d", strings.Join(names[:maxNames], ", "), more)
	}
	return strings.Join(names, ", ")
}
