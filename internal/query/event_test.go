package query

import (
	"slices"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestReason(t *testing.T) {
	tests := []struct {
		name    string
		status  model.Status
		payload string
		want    string
	}{
		{"flux, argocd and record", model.StatusFailed, `{"message":" timeout waiting for: [Deployment/api]\n","revision":"x"}`, "timeout waiting for: [Deployment/api]"},
		{"degraded", model.StatusDegraded, `{"message":"probe failed"}`, "probe failed"},
		{"wrap", model.StatusFailed, `{"exit_code":137}`, "It ended with exit code 137."},
		{"a message beats the exit code", model.StatusFailed, `{"exit_code":1,"message":"no such chart"}`, "no such chart"},
		{"it worked", model.StatusSucceeded, `{"message":"Reconciliation finished"}`, ""},
		{"no message", model.StatusFailed, `{"revision":"x"}`, ""},
		{"a message of another type", model.StatusFailed, `{"message":{"text":"x"}}`, ""},
		{"not an object", model.StatusFailed, `[1]`, ""},
		{"no payload", model.StatusFailed, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Reason(model.Event{Status: tt.status, Payload: tt.payload}); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// about reports on the event that was stored under name.
func (h history) about(name string) *EventReport {
	h.t.Helper()
	events, err := h.st.EventsInWindow(h.t.Context(), pnow.AddDate(-1, 0, 0), pnow, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	i := slices.IndexFunc(events, func(e model.Event) bool { return e.Title == name })
	if i < 0 {
		h.t.Fatalf("no event %q", name)
	}
	ev, err := h.st.EventByID(h.t.Context(), events[i].ID)
	if err != nil {
		h.t.Fatal(err)
	}
	r, err := AboutEvent(h.t.Context(), h.st, resolver(h.t), nil, *ev)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func failed(e *model.Event) {
	e.Status, e.Title, e.Payload = model.StatusFailed, "broken", `{"message":"no DATABASE_URL"}`
}

func in(cluster string) func(*model.Event) { return func(e *model.Event) { e.Cluster = cluster } }

func title(e *model.Event) string {
	if e == nil {
		return ""
	}
	return e.Artifact[len("ghcr.io/acme/api:sha-"):]
}

func TestAboutAFailedDeploy(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "first", "alice", "aaaaaaa", 50)
	h.pr("2", "second", "bob", "bbbbbbb", 40)
	h.pr("3", "third", "carol", "ccccccc", 30)
	h.pr("4", "fourth", "carol", "ddddddd", 10)
	h.deploy("api", "prod", "aaaaaaa", 48, in("eu"))
	h.deploy("api", "prod", "bbbbbbb", 29, in("us"))
	h.deploy("api", "staging", "ccccccc", 29)
	h.deploy("api", "prod", "ccccccc", 28, in("eu"), failed)

	r := h.about("broken")
	if r.Reason != "no DATABASE_URL" || title(r.Previous) != "aaaaaaa" || r.Later != nil {
		t.Errorf("reason %q, previous %q, later %q", r.Reason, title(r.Previous), title(r.Later))
	}
	if r.Previous.Payload != "" {
		t.Error("the previous deploy carries its payload")
	}
	b := r.Brought
	if b == nil || b.Current != "sha-aaaaaaa" || b.Next != "sha-ccccccc" || !b.Complete {
		t.Fatalf("brought %+v", b)
	}
	var numbers []string
	for _, c := range b.Changes {
		numbers = append(numbers, c.Number)
	}
	if !slices.Equal(numbers, []string{"#3", "#2"}) {
		t.Errorf("changes %v", numbers)
	}

	h.deploy("api", "prod", "ccccccc", 20, in("eu"))
	h.deploy("api", "prod", "ddddddd", 9, in("eu"))
	if got := title(h.about("broken").Later); got != "ccccccc" {
		t.Errorf("later %q, want the first that worked", got)
	}
}

func TestAboutChangedObjects(t *testing.T) {
	h := newHistory(t)
	h.put("Kustomization infra/cert: Deployment cert configured", 1, model.KindDeploy, func(e *model.Event) {
		e.Payload = `{"changes":["Deployment/infra/cert configured","ClusterRole/cert deleted"]}`
	})
	h.put("somebody else's", 1, model.KindManual, func(e *model.Event) { e.Payload = `{"changes":3}` })
	if r := h.about("Kustomization infra/cert: Deployment cert configured"); !slices.Equal(r.Changed, []string{"Deployment/infra/cert configured", "ClusterRole/cert deleted"}) {
		t.Errorf("%q", r.Changed)
	}
	if r := h.about("somebody else's"); r.Changed != nil {
		t.Errorf("%q", r.Changed)
	}
}

func TestAboutOtherEvents(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "first", "alice", "aaaaaaa", 50)
	h.deploy("api", "prod", "aaaaaaa", 48, func(e *model.Event) { e.Title = "first deploy" })
	h.deploy("api", "prod", "aaaaaaa", 40, failed)
	h.put("lost", 30, model.KindDeploy, func(e *model.Event) { e.Status, e.Payload = model.StatusFailed, `{"message":"x"}` })

	if r := h.about("first deploy"); r.Reason != "" || r.Previous != nil || r.Later != nil || !slices.Equal(r.Brought.Notes, []string{"never deployed to prod before"}) {
		t.Errorf("first deploy: %+v, %+v", r, r.Brought)
	}
	if r := h.about("broken"); title(r.Previous) != "aaaaaaa" || len(r.Brought.Changes) != 0 || !slices.Equal(r.Brought.Notes, []string{"the same version had worked there before"}) {
		t.Errorf("same version: %+v, %+v", r, r.Brought)
	}
	if r := h.about("PR #1 merged: first"); r.Previous != nil || r.Brought != nil {
		t.Errorf("a merge: %+v", r)
	}
	if r := h.about("lost"); r.Reason != "x" || r.Previous != nil || r.Brought != nil {
		t.Errorf("no env or service: %+v", r)
	}
}

func TestAttempts(t *testing.T) {
	h := newHistory(t)
	h.deploy("api", "prod", "aaaaaaa", 60)
	h.deploy("api", "prod", "bbbbbbb", 30, failed, func(e *model.Event) {
		e.Payload = `{"message":"timeout","attempts":7,"last_attempt":"2026-12-24T11:45:00Z","last_message":"no such secret\n"}`
	})
	r := h.about("broken")
	if r.Attempts != 7 || r.LastAttempt == nil || r.LastAttempt.Format("15:04") != "11:45" || r.Reason != "timeout" || r.LastReason != "no such secret" {
		t.Errorf("%+v", r)
	}
	h.deploy("web", "prod", "ccccccc", 30, func(e *model.Event) { e.Title, e.Payload = "once", `{"message":"fine","attempts":"some"}` })
	if r := h.about("once"); r.Attempts != 0 || r.LastAttempt != nil || r.LastReason != "" {
		t.Errorf("%+v", r)
	}
}
