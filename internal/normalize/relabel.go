package normalize

import (
	"cmp"
	"slices"

	"github.com/migueljfsc/wtc/internal/model"
)

// Relabel files a stored event under the current rules, as if it came in today, and
// reports whether that changes anything. Whatever its source said stays, and so does
// the owner of a service that stays: it says who owned it then.
func (e *Engine) Relabel(ev model.Event) (now model.Event, changed bool, err error) {
	if ev.Facts == "" {
		return ev, false, nil // the rules never saw it
	}
	r, err := decodeRecord(ev.Facts)
	if err != nil {
		return ev, false, err
	}
	now = ev
	for _, field := range r.Filled {
		setField(&now, field, "")
	}
	now.Places = nil
	said, placed := now, r.Placed
	if err := e.label(&now, &r); err != nil {
		return ev, false, err
	}
	now.Kind = cmp.Or(now.Kind, ev.Kind)
	owned := map[string]string{}
	for _, p := range ev.Everywhere() {
		owned[p.Service] = cmp.Or(owned[p.Service], p.Owner)
	}
	owner := func(service, found string) string { return cmp.Or(owned[service], found) }
	now.Owner = owner(now.Service, now.Owner)
	for i, p := range now.Places {
		now.Places[i].Owner = owner(p.Service, p.Owner)
	}

	same := r.Placed == placed && now.Payload == ev.Payload && slices.Equal(now.Places, ev.Places)
	for _, field := range recorded {
		same = same && FieldValue(&now, field) == FieldValue(&ev, field)
	}
	if same {
		return ev, false, nil
	}
	r.Filled = filled(said, now)
	now.Facts = r.String()
	return now, true, nil
}
