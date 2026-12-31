package query

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// Blast ranks the changes most likely to have caused an alert —
// or, anchored on a change, the alerts that fired after it. The score is a
// documented deterministic heuristic (recency/env/service/kind/status),
// never ML: same inputs, same ranking.

// Blast directions. Causes looks BACK from the anchor at changes; effects
// looks FORWARD from a change at alerts ("did my deploy cause noise?").
const (
	DirectionCauses  = "causes"
	DirectionEffects = "effects"
)

// Fixed v1 scoring weights, documented in the CLI help. Tunability can come
// later; determinism is the contract.
const (
	blastRecencyMax  = 30 // linear within the window: at the anchor 30 → edge 0
	blastSameEnv     = 30 // the hard signal — same blast radius
	blastSameService = 20 // booster only: alerts often lack a clean service
	blastFailedBump  = 10 // a failed/degraded change right before an alert
)

// blastKindWeight biases toward kinds that alter running systems over kinds
// that merely record intent. Alerts are never suspects (weight absent — they
// are excluded from the candidate query entirely).
var blastKindWeight = map[model.Kind]int{
	model.KindDeploy:       15,
	model.KindRollback:     15,
	model.KindRemoval:      15,
	model.KindConfigChange: 15,
	model.KindSchemaChange: 15,
	model.KindInfraChange:  12,
	model.KindManual:       10,
	model.KindMerge:        5,
	model.KindPush:         5,
	model.KindBuild:        2,
}

const (
	blastDefaultLimit = 20
	blastMaxLimit     = 100
	blastCandidateCap = 1000 // store maxLimit — one page of candidates
	blastLaterPages   = 5    // pages of alerts resolved after the window
)

// DefaultBlastWindow is how far a blast query looks: back for causes, forward for
// effects.
const DefaultBlastWindow = 2 * time.Hour

// BlastInput anchors a blast query. Anchor is the resolved anchor event (nil
// when anchored on a bare timestamp); TS is the anchor instant either way — for
// a resolved alert, when it began (Event.Began).
// Env/Service override the anchor's scoring context — required for a bare-ts
// anchor to enable the same-env signal.
type BlastInput struct {
	Tags    *normalize.TagResolver // to name what the suspects brought
	Anchor  *model.Event
	TS      time.Time
	Env     string
	Service string
	Window  time.Duration // <= 0 → 2h
	Limit   int           // <= 0 → 20, capped at 100
}

// BlastSuspect is one ranked candidate with its score breakdown.
type BlastSuspect struct {
	Event   model.Event `json:"event"`
	Score   int         `json:"score"`
	Reasons []string    `json:"reasons"`
}

// BlastReport is the ranked answer to "what likely caused this?" (causes) or
// "what fired after this?" (effects).
type BlastReport struct {
	Anchor    *model.Event   `json:"anchor,omitempty"` // nil for bare-ts anchors
	AnchorTS  time.Time      `json:"anchor_ts"`
	Direction string         `json:"direction"` // causes | effects
	Env       string         `json:"env,omitempty"`
	Service   string         `json:"service,omitempty"`
	WindowMS  int64          `json:"window_ms"`
	Suspects  []BlastSuspect `json:"suspects"`
	LastQuiet *QuietVersion  `json:"last_quiet_version,omitempty"` // when the first suspect is a deploy
	Notes     []string       `json:"notes,omitempty"`
}

// Blast ranks suspects around the anchor. Direction is inferred: an alert
// anchor (or a bare timestamp) looks back at changes; a change anchor looks
// forward at alerts. Env stays a ranking signal, never a hard filter — a
// mis-inferred alert env must not hide the true cause.
func Blast(ctx context.Context, st *store.Store, in BlastInput) (*BlastReport, error) {
	limit := min(cmp.Or(max(in.Limit, 0), blastDefaultLimit), blastMaxLimit)
	in.Limit = blastMaxLimit
	r, err := rank(ctx, st, in)
	if err != nil {
		return nil, err
	}
	if err := r.joinMerges(ctx, st, in.Tags); err != nil {
		return nil, err
	}
	r.Suspects = r.Suspects[:min(len(r.Suspects), limit)]
	if r.Direction == DirectionCauses && len(r.Suspects) > 0 {
		from := in.TS.Add(-time.Duration(r.WindowMS) * time.Millisecond)
		if r.LastQuiet, err = lastQuiet(ctx, st, r.Suspects[0].Event, from); err != nil {
			return nil, err
		}
	}
	events := []*model.Event{r.Anchor}
	for i := range r.Suspects {
		events = append(events, &r.Suspects[i].Event)
	}
	if r.LastQuiet != nil {
		events = append(events, &r.LastQuiet.Event)
	}
	return r, nameEach(ctx, st, in.Tags, events...)
}

// joinMerges leaves out the merges whose deploy is a suspect, too: they are one change.
func (r *BlastReport) joinMerges(ctx context.Context, st *store.Store, tags *normalize.TagResolver) error {
	events := make([]model.Event, len(r.Suspects))
	for i, s := range r.Suspects {
		events[i] = s.Event
	}
	if err := LinkDeploys(ctx, st, tags, events); err != nil {
		return err
	}
	left := map[string]model.Event{}
	for _, e := range model.JoinMerges(events) {
		left[e.ID] = e
	}
	r.Suspects = slices.DeleteFunc(r.Suspects, func(s BlastSuspect) bool { _, ok := left[s.Event.ID]; return !ok })
	for i := range r.Suspects {
		r.Suspects[i].Event = left[r.Suspects[i].Event.ID]
	}
	return nil
}

func rank(ctx context.Context, st *store.Store, in BlastInput) (*BlastReport, error) {
	window := in.Window
	if window <= 0 {
		window = DefaultBlastWindow
	}
	r := &BlastReport{
		Anchor:    in.Anchor,
		AnchorTS:  in.TS,
		Direction: DirectionCauses,
		WindowMS:  window.Milliseconds(),
		// Suspects starts non-nil: the JSON contract says array, never null.
		Suspects: []BlastSuspect{},
	}

	env, service := in.Env, in.Service
	if in.Anchor != nil {
		if env == "" {
			env = in.Anchor.Env
		}
		if service == "" {
			service = in.Anchor.Service
		}
		if in.Anchor.Kind != model.KindAlert {
			r.Direction = DirectionEffects
		}
	}
	r.Env, r.Service = env, service
	if env == "" {
		r.Notes = append(r.Notes,
			"anchor has no env — the same-env signal is disabled (pass --env to enable it)")
	}

	f := store.Filter{Limit: blastCandidateCap}
	if r.Direction == DirectionCauses {
		f.Since = in.TS.Add(-window)
		f.Until = in.TS
		for k := range blastKindWeight {
			f.Kinds = append(f.Kinds, string(k))
		}
		sort.Strings(f.Kinds) // deterministic SQL, map order is not
	} else {
		f.Since = in.TS
		f.Until = in.TS.Add(window)
		f.Kinds = []string{string(model.KindAlert)}
	}

	events, next, err := st.ListEvents(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("blast candidates: %w", err)
	}
	if next != "" {
		r.Notes = append(r.Notes, fmt.Sprintf(
			"window holds more than %d candidates — scored one page; narrow --window", blastCandidateCap))
	}

	if r.Direction == DirectionEffects {
		later, more, err := resolvedAfter(ctx, st, f.Until)
		if err != nil {
			return nil, fmt.Errorf("blast candidates: %w", err)
		}
		if more {
			r.Notes = append(r.Notes,
				"too many alerts resolved since the window — some long-running ones may be missing")
		}
		events = append(events, later...)
	}

	for _, ev := range events {
		if in.Anchor != nil && ev.ID == in.Anchor.ID {
			continue // the anchor is never its own suspect
		}
		if ev.WasThere() {
			continue
		}
		began := ev.Began()
		if r.Direction == DirectionEffects && (began.Before(in.TS) || began.After(f.Until)) {
			continue // it was already firing, or began after the window
		}
		s := BlastSuspect{Event: ev}

		var age time.Duration
		var side string
		if r.Direction == DirectionCauses {
			age, side = in.TS.Sub(ev.TS), "before"
		} else {
			age, side = began.Sub(in.TS), "after"
		}
		rec := int(math.Round(blastRecencyMax * (1 - float64(age)/float64(window))))
		if rec < 0 {
			rec = 0
		}
		s.Score += rec
		s.Reasons = append(s.Reasons, fmt.Sprintf("%s %s", age.Round(time.Second), side))

		inEnv, ofService := inCommon(&ev, env, service)
		if inEnv {
			s.Score += blastSameEnv
			s.Reasons = append(s.Reasons, "same env ("+env+")")
		}
		if ofService {
			s.Score += blastSameService
			s.Reasons = append(s.Reasons, "same service ("+service+")")
		}
		if r.Direction == DirectionCauses {
			if w := blastKindWeight[ev.Kind]; w > 0 {
				s.Score += w
				s.Reasons = append(s.Reasons, string(ev.Kind))
			}
			if ev.Status == model.StatusFailed || ev.Status == model.StatusDegraded {
				s.Score += blastFailedBump
				s.Reasons = append(s.Reasons, string(ev.Status))
			}
		}
		r.Suspects = append(r.Suspects, s)
	}

	anchorTS := in.TS
	sort.Slice(r.Suspects, func(i, j int) bool {
		a, b := r.Suspects[i], r.Suspects[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		da, db := absDur(a.Event.Began().Sub(anchorTS)), absDur(b.Event.Began().Sub(anchorTS))
		if da != db {
			return da < db
		}
		return a.Event.ID < b.Event.ID
	})
	r.Suspects = r.Suspects[:min(len(r.Suspects), in.Limit)]
	if len(r.Suspects) == 0 {
		noun := "changes"
		if r.Direction == DirectionEffects {
			noun = "alerts"
		}
		r.Notes = append(r.Notes, "no "+noun+" in the window")
	}
	return r, nil
}

// resolvedAfter lists the alerts that resolved after t: one that began inside
// the window but outlasted it is stored under its end time. more is true when
// there were too many to read.
func resolvedAfter(ctx context.Context, st *store.Store, t time.Time) (out []model.Event, more bool, err error) {
	f := store.Filter{
		Kinds:    []string{string(model.KindAlert)},
		Statuses: []string{string(model.StatusSucceeded)},
		Since:    t.Add(time.Millisecond), // the window itself includes t
		Limit:    blastCandidateCap,
	}
	for range blastLaterPages {
		page, next, err := st.ListEvents(ctx, f)
		if err != nil {
			return nil, false, err
		}
		out = append(out, page...)
		if next == "" {
			return out, false, nil
		}
		f.Cursor = next
	}
	return out, true, nil
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// inCommon says what the event has in common with an env and a service, by the one of
// its places that is closest to them.
func inCommon(ev *model.Event, env, service string) (inEnv, ofService bool) {
	best := 0
	for _, p := range ev.Everywhere() {
		e, s, score := env != "" && p.Env == env, service != "" && p.Service == service, 0
		if e {
			score += blastSameEnv
		}
		if s {
			score += blastSameService
		}
		if score > best {
			inEnv, ofService, best = e, s, score
		}
	}
	return inEnv, ofService
}
