package normalize

import (
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestEngineHolderSwap(t *testing.T) {
	a, err := NewEngine([]Rule{{Match: RuleMatch{Source: "flux"}, Set: RuleSet{Env: "before"}}})
	if err != nil {
		t.Fatal(err)
	}
	h := NewEngineHolder(a)

	ev := &model.Event{}
	if err := h.Load().Apply(ev, Facts{Source: "flux"}); err != nil {
		t.Fatal(err)
	}
	if ev.Env != "before" {
		t.Fatalf("Env = %q, want before", ev.Env)
	}

	// Hot-swap a rebuilt engine; subsequent Apply uses the new rules.
	b, err := NewEngine([]Rule{{Match: RuleMatch{Source: "flux"}, Set: RuleSet{Env: "after"}}})
	if err != nil {
		t.Fatal(err)
	}
	h.Swap(b)

	ev2 := &model.Event{}
	if err := h.Load().Apply(ev2, Facts{Source: "flux"}); err != nil {
		t.Fatal(err)
	}
	if ev2.Env != "after" {
		t.Fatalf("after swap Env = %q, want after", ev2.Env)
	}
}

// Once new rules are in place, nothing filed under the old ones is still on its way.
func TestSwapWaitsForWhatIsUnderWay(t *testing.T) {
	old, current := mustEngine(t, nil), mustEngine(t, nil)
	h := NewEngineHolder(old)
	began, finish, swapped := make(chan struct{}), make(chan struct{}), make(chan struct{})
	stored := false
	go func() {
		_ = h.Use(func(e *Engine) error {
			if e != old {
				t.Error("not the current rules")
			}
			close(began)
			<-finish
			stored = true
			return nil
		})
	}()
	<-began
	go func() { h.Swap(current); close(swapped) }()
	select {
	case <-swapped:
		t.Error("didn't wait")
	case <-time.After(20 * time.Millisecond):
	}
	close(finish)
	<-swapped
	if !stored || h.Load() != current {
		t.Errorf("stored %v", stored)
	}
}
