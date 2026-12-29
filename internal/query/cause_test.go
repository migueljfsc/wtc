package query

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// change is one stored event, ago before the alert at bt0.
type change struct {
	name     string
	ago      time.Duration
	kind     model.Kind
	status   model.Status
	env, svc string
	cluster  string
	version  string
	lasted   time.Duration // resolved alerts
}

func deployed(name string, ago time.Duration, version string) change {
	return change{name: name, ago: ago, kind: model.KindDeploy, status: model.StatusSucceeded, env: "prod", svc: "api", version: version}
}

func alerted(name string, ago, lasted time.Duration) change {
	return change{name: name, ago: ago, kind: model.KindAlert, status: model.StatusSucceeded, env: "prod", svc: "api", lasted: lasted}
}

func (c change) with(mut func(*change)) change { mut(&c); return c }

// ledger stores the changes and an alert on api in prod, firing at bt0.
func ledger(t *testing.T, changes ...change) (*store.Store, model.Event) {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	put := func(c change) model.Event {
		ev := model.Event{
			ID: model.NewID(), TS: bt0.Add(-c.ago), IngestedAt: bt0, Source: model.SourceGeneric,
			Kind: c.kind, Status: c.status, Env: c.env, Service: c.svc, Cluster: c.cluster,
			Title: c.name, DedupKey: c.name,
		}
		if c.version != "" {
			ev.Artifact = "ghcr.io/acme/api:" + c.version
		}
		if c.lasted > 0 {
			ev.TS = ev.TS.Add(c.lasted) // stored under its end
			ms := c.lasted.Milliseconds()
			ev.DurationMS = &ms
		}
		if _, _, err := st.Ingest(context.Background(), &ev); err != nil {
			t.Fatalf("store %s: %v", c.name, err)
		}
		return ev
	}
	for _, c := range changes {
		put(c)
	}
	return st, put(change{name: "alert", kind: model.KindAlert, status: model.StatusStarted, env: "prod", svc: "api"})
}

func TestAlertCauseNamesOnlyWhatItCanStandBehind(t *testing.T) {
	min := time.Minute
	tests := []struct {
		name    string
		changes []change
		alert   func(*model.Event)
		want    string // title of the cause, "" = none
		others  int
	}{
		{"the deploy before it", []change{deployed("d", 12*min, "v2")}, nil, "d", 0},
		{"same service beats closer", []change{
			deployed("api", 20*min, "v2"),
			deployed("web", 5*min, "v9").with(func(c *change) { c.svc = "web" }),
		}, nil, "api", 1},
		{"another service of the env, if that's all there is", []change{
			deployed("web", 5*min, "v9").with(func(c *change) { c.svc = "web" }),
		}, nil, "web", 0},
		{"never another env", []change{
			deployed("staging", 5*min, "v2").with(func(c *change) { c.env = "staging" }),
		}, nil, "", 0},
		{"never a build or merge", []change{
			deployed("build", 5*min, "v2").with(func(c *change) { c.kind = model.KindBuild }),
			deployed("merge", 6*min, "").with(func(c *change) { c.kind = model.KindMerge }),
		}, nil, "", 0},
		{"config counts", []change{
			deployed("limits", 5*min, "").with(func(c *change) { c.kind = model.KindConfigChange }),
		}, nil, "limits", 0},
		{"too long ago", []change{deployed("d", 3*time.Hour, "v2")}, nil, "", 0},
		{"alert without env goes by service", []change{
			deployed("api", 20*min, "v2"),
			deployed("web", 5*min, "v9").with(func(c *change) { c.svc = "web" }),
		}, func(e *model.Event) { e.Env = "" }, "api", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, alert := ledger(t, tt.changes...)
			if tt.alert != nil {
				tt.alert(&alert)
			}
			got, err := AlertCause(context.Background(), st, defaultTags(t), alert)
			if err != nil || got == nil {
				t.Fatalf("AlertCause = %v, %v", got, err)
			}
			title := ""
			if got.Event != nil {
				title = got.Event.Title
			}
			if title != tt.want || got.Others != tt.others {
				t.Errorf("cause %q and %d others, want %q and %d", title, got.Others, tt.want, tt.others)
			}
			if got.WindowMS != DefaultBlastWindow.Milliseconds() {
				t.Errorf("window %d ms", got.WindowMS)
			}
		})
	}

	t.Run("an alert that says nothing about where", func(t *testing.T) {
		st, alert := ledger(t, deployed("d", 12*min, "v2"))
		alert.Env, alert.Service = "", ""
		if got, err := AlertCause(context.Background(), st, defaultTags(t), alert); got != nil || err != nil {
			t.Errorf("AlertCause = %+v, %v; want nothing", got, err)
		}
	})
}

// A deploy brings changes, and a rollback takes them away.
func TestCauseCountsWhatItBrought(t *testing.T) {
	h := newHistory(t)
	h.pr("1", "List orders", "alice", "aaa1111", 20)
	h.pr("2", "Cache prices", "bob", "bbb2222", 19)
	h.pr("3", "Sort orders", "bob", "ccc3333", 18)
	h.deploy("api", "prod", "aaa1111", 10)
	h.deploy("api", "prod", "ccc3333", 5)
	h.deploy("api", "prod", "aaa1111", 2)
	for at, want := range map[float64]int{4.9: 2, 1.9: 0} {
		h.put("alert", at, model.KindAlert, func(e *model.Event) {
			e.Env, e.Service, e.DedupKey = "prod", "api", fmt.Sprint(at)
		})
		alerts, _, err := h.st.ListEvents(t.Context(), store.Filter{Kinds: []string{"alert"}, Limit: 5})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(alerts, func(e model.Event) bool { return e.DedupKey == fmt.Sprint(at) })
		c, err := AlertCause(t.Context(), h.st, defaultTags(t), alerts[i])
		if err != nil || c.Event == nil || c.Brought != want {
			t.Errorf("%v h ago: %+v, %v; want %d changes", at, c, err, want)
		}
	}
}

func TestLastQuietVersion(t *testing.T) {
	const h = time.Hour
	suspect := deployed("suspect", 12*time.Minute, "v5")
	tests := []struct {
		name    string
		changes []change
		want    string
		ran     time.Duration
	}{
		{"the one before", []change{deployed("a", 30*h, "v4"), suspect}, "v4", 30*h - 12*time.Minute},
		{"nothing before", []change{suspect}, "", 0},
		{"skips one that had an alert", []change{
			deployed("a", 50*h, "v3"), deployed("b", 30*h, "v4"), alerted("x", 20*h, h), suspect,
		}, "v3", 20 * h},
		{"an alert that ended later still counts for when it began", []change{
			deployed("a", 50*h, "v3"), alerted("x", 31*h, 5*h), deployed("b", 30*h, "v4"), suspect,
		}, "v4", 30*h - 12*time.Minute},
		{"another service's alert doesn't count", []change{
			deployed("a", 30*h, "v4"), alerted("x", 20*h, h).with(func(c *change) { c.svc = "web" }), suspect,
		}, "v4", 30*h - 12*time.Minute},
		{"a failed deploy never ran", []change{
			deployed("a", 50*h, "v3"),
			deployed("b", 30*h, "v4").with(func(c *change) { c.status = model.StatusFailed }), suspect,
		}, "v3", 50*h - 12*time.Minute},
		{"deployed again is one run", []change{
			deployed("a", 50*h, "v4"), deployed("b", 30*h, "v4"), suspect,
		}, "v4", 50*h - 12*time.Minute},
		{"reported twice within the window", []change{
			deployed("a", 30*h, "v4"), deployed("again", 15*time.Minute, "v5"), suspect,
		}, "v4", 30*h - 15*time.Minute},
		{"the version didn't change", []change{
			deployed("a", 50*h, "v4"), deployed("same", 30*h, "v5"), suspect,
		}, "", 0},
		{"other clusters are other histories", []change{
			deployed("a", 30*h, "v4").with(func(c *change) { c.cluster = "eu" }),
			deployed("b", 20*h, "v3").with(func(c *change) { c.cluster = "us" }),
			suspect.with(func(c *change) { c.cluster = "eu" }),
		}, "v4", 30*h - 12*time.Minute},
		{"not for a config change", []change{
			deployed("a", 30*h, "v4"), suspect.with(func(c *change) { c.kind = model.KindConfigChange }),
		}, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, alert := ledger(t, tt.changes...)
			got, err := AlertCause(context.Background(), st, defaultTags(t), alert)
			if err != nil || got == nil || got.Event == nil || got.Event.Title != "suspect" {
				t.Fatalf("AlertCause = %+v, %v; want the suspect", got, err)
			}
			if tt.want == "" {
				if got.LastQuiet != nil {
					t.Fatalf("last quiet version %+v, want none", got.LastQuiet)
				}
				return
			}
			if got.LastQuiet == nil {
				t.Fatalf("no last quiet version, want %s", tt.want)
			}
			if got.LastQuiet.Version != tt.want || got.LastQuiet.RanMS != tt.ran.Milliseconds() {
				t.Errorf("%s ran %s, want %s ran %s", got.LastQuiet.Version,
					time.Duration(got.LastQuiet.RanMS)*time.Millisecond, tt.want, tt.ran)
			}

			// wtc blast gives the same answer for its first suspect.
			r, err := Blast(context.Background(), st, BlastInput{Tags: defaultTags(t), Anchor: &alert, TS: alert.TS})
			if err != nil || r.LastQuiet == nil || r.LastQuiet.Version != tt.want {
				t.Errorf("Blast last quiet version = %+v, %v; want %s", r.LastQuiet, err, tt.want)
			}
		})
	}
}

func TestVersionOf(t *testing.T) {
	const sha = "3899501aa0f1c2d3e4f5a6b7c8d9e0f1a2b3c4d5"
	for _, tt := range []struct{ artifact, ref, want string }{
		{"ghcr.io/acme/api:sha-3899501", sha, "sha-3899501"},
		{"localhost:5000/api:1.2.3-3899501", "", "1.2.3-3899501"},
		{"ghcr.io/acme/api:1.2.3@sha256:abcdef0123456789", "", "1.2.3"},
		{"ghcr.io/acme/api@sha256:abcdef0123456789", "", "abcdef0"},
		{"localhost:5000/api", "", "localhost:5000/api"},
		{"cart@6.7.0", "", "cart@6.7.0"},
		{"", sha, "3899501"},
		{"", "", ""},
	} {
		if got := versionOf(model.Event{Artifact: tt.artifact, Ref: tt.ref}); got != tt.want {
			t.Errorf("versionOf(%q, %q) = %q, want %q", tt.artifact, tt.ref, got, tt.want)
		}
	}
}
