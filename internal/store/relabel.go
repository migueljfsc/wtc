package store

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
)

// relabelPage is how many events are looked at between two writes. Events that arrive
// meanwhile get their turn in between.
const relabelPage = 500

// Relabelling is what filing the stored events under other rules comes to.
type Relabelling struct {
	Checked int           `json:"checked"`
	Changed int           `json:"changed"`
	Failed  int           `json:"failed"` // stay as they are
	Err     error         `json:"-"`      // the first of those
	Changes []LabelChange `json:"changes"`
}

// LabelChange is something that events said and now say otherwise.
type LabelChange struct {
	Field   string  `json:"field"` // env, cluster, namespace, service, kind, actor, owner, or images: the versions that count
	From    string  `json:"from"`  // names of several places are joined by a comma
	To      string  `json:"to"`
	Events  int     `json:"events"`
	Example Example `json:"example"`
}

// Example is one of the events.
type Example struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

const relabelSQL = `UPDATE events SET env = ?, cluster = ?, namespace = ?, service = ?, kind = ?,
	actor = ?, owner = ?, payload = ?, facts = ?, places = ? WHERE id = ? AND facts = ?`

// Relabel runs all events that rules can say something about through file, oldest first,
// and stores what it changes, if store is set. An event that changes meanwhile was filed
// under the current rules by then, and stays. Subscribers aren't told: none of it is new.
func (s *Store) Relabel(ctx context.Context, store bool, file func(model.Event) (model.Event, bool, error)) (Relabelling, error) {
	var run Relabelling
	changes := labelChanges{}
	for after := ""; ; {
		events, err := s.recorded(ctx, after)
		if err != nil {
			return run, err
		}
		if len(events) == 0 {
			run.Changes = changes.sorted()
			return run, nil
		}
		after = events[len(events)-1].ID
		run.Checked += len(events)

		var before, now []model.Event
		for _, ev := range events {
			filed, changed, err := file(ev)
			switch {
			case err != nil:
				run.Failed++
				run.Err = cmp.Or(run.Err, fmt.Errorf("%s: %w", ev.ID, err))
			case changed:
				before, now = append(before, ev), append(now, filed)
			}
		}
		if store && len(now) > 0 {
			if before, now, err = s.storeLabels(ctx, before, now); err != nil {
				return run, err
			}
		}
		run.Changed += len(now)
		for i := range now {
			changes.add(&before[i], &now[i])
		}
	}
}

// recorded reads the next events that have facts.
func (s *Store) recorded(ctx context.Context, after string) ([]model.Event, error) {
	rows, err := s.readDB.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM events WHERE id > ? AND facts IS NOT NULL ORDER BY id LIMIT ?`, after, relabelPage)
	if err != nil {
		return nil, fmt.Errorf("read events to relabel: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var events []model.Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, rows.Err()
}

// storeLabels returns the events that it stored: the others changed meanwhile.
func (s *Store) storeLabels(ctx context.Context, before, now []model.Event) (was, is []model.Event, err error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("relabel: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	update, err := tx.PrepareContext(ctx, s.writeDB.rebind(relabelSQL))
	if err != nil {
		return nil, nil, fmt.Errorf("prepare relabel: %w", err)
	}
	defer func() { _ = update.Close() }()

	for i, ev := range now {
		places, err := encodePlaces(ev.Places)
		if err != nil {
			return nil, nil, err
		}
		var payload any
		if ev.Payload != "" {
			payload = ev.Payload
		}
		r, err := update.ExecContext(ctx, ev.Env, ev.Cluster, ev.Namespace, ev.Service, string(ev.Kind),
			ev.Actor, ev.Owner, payload, ev.Facts, places, ev.ID, before[i].Facts)
		if err != nil {
			return nil, nil, fmt.Errorf("relabel %s: %w", ev.ID, err)
		}
		if n, _ := r.RowsAffected(); n > 0 {
			was, is = append(was, before[i]), append(is, ev)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("relabel: %w", err)
	}
	return was, is, nil
}

type labelChanges map[[3]string]*LabelChange

func (l labelChanges) add(before, now *model.Event) {
	note := func(field, from, to string) {
		c := l[[3]string{field, from, to}]
		if c == nil {
			c = &LabelChange{Field: field, From: from, To: to, Example: Example{now.ID, now.Title}}
			l[[3]string{field, from, to}] = c
		}
		c.Events++
	}
	for _, f := range []struct{ name, from, to string }{
		{"env", strings.Join(before.Envs(), ", "), strings.Join(now.Envs(), ", ")},
		{"service", strings.Join(before.Services(), ", "), strings.Join(now.Services(), ", ")},
		{"cluster", before.Cluster, now.Cluster},
		{"namespace", before.Namespace, now.Namespace},
		{"kind", string(before.Kind), string(now.Kind)},
		{"actor", before.Actor, now.Actor},
		{"owner", before.Owner, now.Owner},
	} {
		if f.from != f.to {
			note(f.name, f.from, f.to)
		}
	}
	if before.Payload != now.Payload {
		note("images", "", "")
	}
}

func (l labelChanges) sorted() []LabelChange {
	out := make([]LabelChange, 0, len(l))
	for _, c := range l {
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b LabelChange) int {
		return cmp.Or(cmp.Compare(b.Events, a.Events), cmp.Compare(a.Field, b.Field), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	return out
}
