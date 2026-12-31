package flux

import (
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestMissedNote(t *testing.T) {
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	m := Missed{Entry: &model.Event{Ref: "b", TS: at}}
	for name, c := range map[string]struct{ before, want model.Release }{
		"nothing was heard of the commit": {
			model.Release{Name: "api", Applied: "0", Values: "a", AppliedAt: at.Add(-time.Hour), Last: "a", Running: "a", Early: "id"},
			model.Release{Name: "api", Applied: "b", AppliedAt: at, Prior: "a", PriorAt: at.Add(-time.Hour), Last: "b", Running: "b"},
		},
		"only that it was applied": {
			model.Release{Name: "api", Applied: "b", AppliedAt: at.Add(-time.Minute), Prior: "a", PriorAt: at.Add(-time.Hour), Waiting: 1, Last: "a", Running: "a"},
			model.Release{Name: "api", Applied: "b", AppliedAt: at.Add(-time.Minute), Prior: "a", PriorAt: at.Add(-time.Hour), Last: "b", Running: "b"},
		},
	} {
		got := c.before
		if m.Note(&got); got != c.want {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, c.want)
		}
	}
}

func TestNoteMissedOnlyWhereItHelps(t *testing.T) {
	kustomization := Report{kustomization: true, Away: time.Now()}
	deploy, removal := model.Event{Kind: model.KindDeploy}, model.Event{Kind: model.KindRemoval}
	for name, c := range map[string]struct {
		report Report
		ev     model.Event
		last   *model.Event
		want   bool
	}{
		"a Kustomization":          {kustomization, deploy, &deploy, true},
		"wtc was there":            {Report{kustomization: true}, deploy, &deploy, false},
		"something else":           {Report{Away: time.Now()}, deploy, &deploy, false},
		"the first ever":           {kustomization, deploy, nil, false},
		"it is deleted":            {kustomization, removal, &deploy, false},
		"it was deleted before it": {kustomization, deploy, &removal, false},
	} {
		if got := c.report.NoteMissed(&c.ev, c.last); got != c.want || IsMarked(&c.ev) != c.want {
			t.Errorf("%s: %v, marked %v", name, got, IsMarked(&c.ev))
		}
	}
}
