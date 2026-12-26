package flux

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// Flux tries an install or upgrade that failed again and again, and with remediation it
// rolls back or uninstalls in between. That is one deploy: the entry of the first
// attempt counts the others.

// helmLog is the first line of the log that helm-controller adds to what it says about a
// failure. It shows the last ten.
var helmLog = regexp.MustCompile(`\n\nLast Helm logs:\s+(\S+): (preparing )?`)

// began returns when a failed attempt started, zero if it doesn't say. Unless the whole
// log is there, that was a little earlier.
func began(e *model.Event) (at time.Time, whole bool) {
	m := helmLog.FindStringSubmatch(said(*e).Message)
	if m == nil {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, m[1])
	if err != nil {
		return time.Time{}, false
	}
	return at, m[2] != ""
}

// Actions are recorded at the end of the dedup key.
var actionInKey = regexp.MustCompile(`:((?:Install|Upgrade|Rollback|Uninstall|Test)(?:Succeeded|Failed))(?::[0-9T:Z-]+)?$`)

func actionOf(e *model.Event) string {
	if m := actionInKey.FindStringSubmatch(e.DedupKey); m != nil {
		return m[1]
	}
	return ""
}

func brokeDeploying(action string) bool {
	return action == "InstallFailed" || action == "UpgradeFailed"
}

// remedies reports whether an entry is about what Flux did because an install or upgrade
// failed, and not because somebody deleted the release.
func remedies(e *model.Event) bool {
	switch actionOf(e) {
	case "RollbackSucceeded", "RollbackFailed":
		return true
	case "UninstallSucceeded", "UninstallFailed":
		return strings.HasPrefix(said(*e).Message, "Helm uninstall remediation ")
	}
	return false
}

// Failing returns the entry of the install or upgrade that a release is stuck with, nil
// when the latest one worked. The entries are the latest about it, newest first.
func Failing(entries []model.Event) *model.Event {
	for i := range entries {
		e := &entries[i]
		switch action := actionOf(e); {
		case brokeDeploying(action):
			return e
		case action != "" && !remedies(e):
			return nil
		}
	}
	return nil
}

// Known returns the entry that a delivery is part of already, nil when it is news.
func (r Report) Known(ev *model.Event, entries []model.Event) *model.Event {
	for i := range entries {
		e := &entries[i]
		if e.DedupKey == ev.DedupKey || e.Attempts().Last.Equal(ev.TS) && (actionOf(e) == r.Action || brokeDeploying(actionOf(e)) && brokeDeploying(r.Action)) {
			return e
		}
	}
	return nil
}

// Repeats returns the entry of the attempt that this one repeats, nil when it is news.
// The entries are the latest about the release, newest first.
func (r Report) Repeats(ev *model.Event, entries []model.Event) *model.Event {
	var e *model.Event
	if brokeDeploying(r.Action) {
		e = Failing(entries)
	} else {
		for i := range entries { // the latest action
			if e = &entries[i]; actionOf(e) != "" {
				break
			}
		}
		if e != nil && (actionOf(e) != r.Action || !remedies(e)) {
			return nil
		}
	}
	if e == nil || e.Ref != ev.Ref || e.Artifact != ev.Artifact {
		return nil
	}
	if ev.Ref == "" && ev.Status == model.StatusFailed && !sameFailure(ev, e) {
		return nil // it can be another version
	}
	return e
}

// AddAttempt counts an attempt on the entry of the first. That one's reason stays: what
// follows can be a consequence.
func AddAttempt(e, attempt *model.Event) {
	before := e.Attempts()
	times := max(before.Times, 1) + 1
	e.Title = fmt.Sprintf("%s, %d times", firstTitle(e), times)
	edit(e, func(set map[string]any) {
		set["attempts"] = times
		if attempt.TS.Before(before.Last) {
			return // it was reported late
		}
		set["last_attempt"] = attempt.TS.UTC().Format(time.RFC3339)
		delete(set, "last_message")
		if attempt.Status == model.StatusFailed && !sameFailure(attempt, e) {
			set["last_message"] = said(*attempt).Message
		}
	})
}

func firstTitle(e *model.Event) string {
	title, _, _ := strings.Cut(e.Title, ", ")
	return title
}

// Overtook finds out whether the last attempt was about this commit, and only reported
// before it. Then the entry that counted it is corrected, and next is the entry that it
// should have had.
//
// A release that was retried before will be retried again, which can wait until then.
func (a *Applied) Overtook(r *model.Release, entries []model.Event, now time.Time) (entry, next *model.Event) {
	e := Failing(entries)
	if e == nil {
		return nil, nil
	}
	last := e.Attempts()
	if last.Times != 2 || a.At.Sub(last.Last).Abs() > overtaking {
		return nil, nil
	}
	n := *e
	n.ID, n.TS, n.IngestedAt, n.Ref = model.NewID(), last.Last, now.UTC(), a.Ref
	n.DedupKey = strings.TrimSuffix(e.DedupKey, e.TS.UTC().Format(time.RFC3339)) + last.Last.UTC().Format(time.RFC3339)
	n.Title = firstTitle(e)
	e.Title = n.Title
	once := func(set map[string]any) {
		delete(set, "attempts")
		delete(set, "last_attempt")
		delete(set, "last_message")
	}
	edit(&n, func(set map[string]any) {
		once(set)
		delete(set, "manifests_commit")
		if last.LastMessage != "" {
			set["message"] = last.LastMessage
		}
	})
	edit(e, once)
	r.Waiting, r.Last = 0, a.Ref
	return e, &n
}
