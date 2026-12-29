package query

import (
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// What became of a version after it arrived, hours before now.
func TestWhereKnowsWhatCameAfter(t *testing.T) {
	const a, b, c = "aaa1111", "bbb2222", "ccc3333"
	incident := func(o overlays) {
		o.deploy("api", "prod", a, 10)
		o.deploy("api", "prod", b, 9)
		o.deploy("api", "prod", a, 8, rollback)
		o.deploy("api", "prod", b, 7)
		o.deploy("api", "prod", a, 6, rollback)
		o.deploy("api", "prod", c, 3)
		o.deploy("api", "prod", c, 2) // with other settings
	}
	for name, tc := range map[string]struct {
		history                     func(overlays)
		sha                         string
		applied, again, back, after float64 // zero for never
	}{
		"runs":                        {incident, c, 3, 0, 0, 0},
		"undone twice, then replaced": {incident, b, 9, 7, 0, 3},
		"went back to it":             {incident, a, 10, 6, 0, 3},
		"undone": {func(o overlays) {
			o.deploy("api", "prod", a, 10)
			o.deploy("api", "prod", b, 9)
			o.deploy("api", "prod", a, 8, rollback)
			o.deploy("api", "prod", a, 7)
		}, b, 9, 0, 8, 0},
		"back with a commit that didn't set it": {func(o overlays) {
			o.bump("ddd1111", "api", "prod", 11, prodFile+"=1-"+a+">2-"+b)
			o.deploy("api", "prod", "", 10, manifests("ddd1111"))
			o.deploy("api", "prod", a, 9, rollback)
			o.commit("ddd2222", 8)
			o.deploy("api", "prod", "", 7, manifests("ddd2222"))
		}, b, 10, 7, 0, 0},
		"failed first": {func(o overlays) {
			o.deploy("api", "prod", b, 9, failed)
			o.deploy("api", "prod", b, 8)
		}, b, 8, 0, 0, 0},
		"only failed": {func(o overlays) {
			o.deploy("api", "prod", a, 10)
			o.deploy("api", "prod", b, 9, failed)
			o.deploy("api", "prod", b, 8, failed)
		}, b, 8, 0, 0, 0},
		"failed, then the next one": {func(o overlays) {
			o.deploy("api", "prod", b, 9, failed)
			o.deploy("api", "prod", c, 8)
		}, b, 9, 0, 0, 8},
		"on two clusters": {func(o overlays) {
			o.deploy("api", "prod", b, 9, onCluster("eu"))
			o.deploy("api", "prod", b, 8, onCluster("us"))
			o.deploy("api", "prod", b, 7, onCluster("eu"))
			o.deploy("api", "prod", c, 6, onCluster("eu"))
		}, b, 8, 0, 0, 0},
		"replaced on both": {func(o overlays) {
			o.deploy("api", "prod", b, 9, onCluster("eu"))
			o.deploy("api", "prod", b, 8, onCluster("us"))
			o.deploy("api", "prod", c, 6, onCluster("eu"))
			o.deploy("api", "prod", c, 5, onCluster("us"))
		}, b, 8, 0, 0, 5},
		"back on one of two": {func(o overlays) {
			o.deploy("api", "prod", a, 10, onCluster("eu"))
			o.deploy("api", "prod", b, 9, onCluster("eu"))
			o.deploy("api", "prod", b, 8, onCluster("us"))
			o.deploy("api", "prod", a, 7, onCluster("eu"), rollback)
			o.deploy("api", "prod", c, 6, onCluster("us"))
		}, b, 8, 0, 0, 6},
	} {
		t.Run(name, func(t *testing.T) {
			o := overlays{newHistory(t)}
			tc.history(o)
			r, err := Where(t.Context(), o.st, defaultTags(t), tc.sha, nil)
			if err != nil || len(r.Envs) != 1 {
				t.Fatalf("%+v, %v", r, err)
			}
			e := r.Envs[0]
			for what, got := range map[string]struct {
				event *model.Event
				want  float64
			}{"applied": {e.Applied, tc.applied}, "again": {e.Again, tc.again}, "rolled back": {e.RolledBack, tc.back}, "replaced": {e.Replaced, tc.after}} {
				hours := 0.0
				if got.event != nil {
					hours = pnow.Sub(got.event.TS).Hours()
					if got.event.Deployed == nil {
						t.Errorf("%s: no version", what)
					}
				}
				if hours != got.want {
					t.Errorf("%s: %v hours ago, want %v", what, hours, got.want)
				}
			}
		})
	}
}

// The time from merge to deploy ends when the version arrived, not when it came back.
func TestWhereLag(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 10)
	h.deploy("api", "prod", "aaa1111", 9)
	h.deploy("api", "prod", "bbb2222", 8)
	h.deploy("api", "prod", "aaa1111", 7, rollback)
	r, err := Where(t.Context(), h.st, defaultTags(t), "aaa1111", nil)
	if err != nil || len(r.Envs) != 1 || r.Envs[0].LagMS == nil || *r.Envs[0].LagMS != time.Hour.Milliseconds() {
		t.Errorf("%+v, %v", r, err)
	}
}
