package query

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// gone says what a report would mark, one place per line.
func (h history) gone(scope store.AggScope) (*GoneReport, string) {
	h.t.Helper()
	r, err := Gone(h.t.Context(), h.st, scope)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, i := range r.Items {
		out = append(out, strings.Join(strings.Fields(fmt.Sprint(i.Env, " ", i.Cluster, " ", i.Service, " ", i.Version, " ", i.Status)), " "))
	}
	return r, strings.Join(out, "\n")
}

// markGone records it, some hours ago.
func (h history) markGone(scope store.AggScope, hours float64) {
	h.t.Helper()
	r, _ := h.gone(scope)
	ev := r.Event()
	h.put(ev.Title, hours, ev.Kind, func(e *model.Event) {
		e.Source, e.Repo, e.Status = model.SourceManual, "", ev.Status
		e.Env, e.Cluster, e.Service, e.Owner, e.Places = ev.Env, ev.Cluster, ev.Service, ev.Owner, ev.Places
	})
}

func on(cluster string) func(*model.Event) { return func(e *model.Event) { e.Cluster = cluster } }

func broken(e *model.Event) { e.Status = model.StatusFailed }

func estate(t *testing.T) overlays {
	o := overlays{newHistory(t)}
	o.pr("1", "Base", "ana", "aaaaaaa", 300)
	for _, env := range []string{"old", "prod"} {
		cluster := "eks-" + env
		o.deploy("api", env, "aaaaaaa", 200, on(cluster), func(e *model.Event) { e.Owner = "shop" })
		o.deploy("web", env, "bbbbbbb", 190, on(cluster), func(e *model.Event) { e.Owner = "shop" })
	}
	o.deploy("web", "old", "ccccccc", 180, on("eks-old"), broken)
	o.deploy("jobs", "old", "ddddddd", 170, on("eks-old"), broken)
	o.deploy("api", "prod", "aaaaaaa", 160, on("eks-old"))
	o.deploy("web", "pr-7", "eeeeeee", 150, on("eks-old"))
	o.put("ALTER", 140, model.KindSchemaChange, func(e *model.Event) {
		e.Service, e.Env, e.Cluster, e.Status = "db", "old", "eks-old", model.StatusFailed
	})
	o.put("only a merge", 130, model.KindMerge, func(e *model.Event) { e.Env = "qa" })
	o.put("only an alert", 130, model.KindAlert, func(e *model.Event) { e.Cluster = "eks-tools" })
	return o
}

func TestGone(t *testing.T) {
	o := estate(t)
	for _, tt := range []struct {
		name  string
		scope store.AggScope
		title string
		want  []string
	}{
		{"an environment", store.AggScope{Envs: []string{"old"}}, "environment old is gone", []string{
			"old eks-old api sha-aaaaaaa succeeded", "old eks-old db failed", "old eks-old jobs sha-ddddddd failed", "old eks-old web sha-bbbbbbb failed"}},
		{"a cluster", store.AggScope{Clusters: []string{"eks-old"}}, "cluster eks-old is gone", []string{
			"old eks-old api sha-aaaaaaa succeeded", "old eks-old db failed", "old eks-old jobs sha-ddddddd failed", "old eks-old web sha-bbbbbbb failed",
			"pr-7 eks-old web sha-eeeeeee succeeded", "prod eks-old api sha-aaaaaaa succeeded"}},
		{"a service", store.AggScope{Services: []string{"web"}}, "service web is gone", []string{
			"old eks-old web sha-bbbbbbb failed", "pr-7 eks-old web sha-eeeeeee succeeded", "prod eks-prod web sha-bbbbbbb succeeded"}},
		{"a service somewhere", store.AggScope{Services: []string{"web", "api"}, Envs: []string{"prod"}, Clusters: []string{"eks-prod"}},
			"services web, api in prod on eks-prod are gone", []string{"prod eks-prod api sha-aaaaaaa succeeded", "prod eks-prod web sha-bbbbbbb succeeded"}},
		{"an environment on one cluster", store.AggScope{Envs: []string{"prod"}, Clusters: []string{"eks-old"}},
			"environment prod on eks-old is gone", []string{"prod eks-old api sha-aaaaaaa succeeded"}},
		{"nothing ever ran there", store.AggScope{Envs: []string{"qa"}}, "environment qa is gone", []string{"qa"}},
		{"nobody knows it", store.AggScope{Envs: []string{"pord"}}, "environment pord is gone", nil},
		{"nothing ever ran on it", store.AggScope{Clusters: []string{"eks-tools"}}, "cluster eks-tools is gone", []string{"eks-tools"}},
		{"nobody knows the cluster", store.AggScope{Clusters: []string{"esk-old"}}, "cluster esk-old is gone", nil},
		{"not together", store.AggScope{Envs: []string{"qa"}, Clusters: []string{"eks-old"}}, "environment qa on eks-old is gone", nil},
		{"no such service there", store.AggScope{Envs: []string{"qa"}, Services: []string{"api"}}, "service api in qa is gone", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, got := o.gone(tt.scope)
			if want := strings.Join(tt.want, "\n"); got != want {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
			if r.Title != tt.title {
				t.Errorf("title %q, want %q", r.Title, tt.title)
			}
		})
	}
}

func TestGoneEvent(t *testing.T) {
	o := estate(t)
	r, _ := o.gone(store.AggScope{Clusters: []string{"eks-old"}})
	ev := r.Event()
	if ev.Kind != model.KindRemoval || ev.Status != model.StatusSucceeded || ev.Title != "cluster eks-old is gone" {
		t.Errorf("%+v", ev)
	}
	if len(ev.Places) != 6 || ev.Env != "old" || ev.Cluster != "eks-old" || ev.Service != "" || ev.Owner != "" || ev.Places[0].Owner != "shop" {
		t.Errorf("it names %+v and %+v", ev.Place(), ev.Places)
	}
	// All about one service: filters by service find it without looking at the places.
	r, _ = o.gone(store.AggScope{Services: []string{"api"}})
	if ev = r.Event(); ev.Service != "api" || len(ev.Places) != 3 {
		t.Errorf("it names %+v and %+v", ev.Place(), ev.Places)
	}
	r, _ = o.gone(store.AggScope{Services: []string{"jobs"}})
	if ev = r.Event(); ev.Service != "jobs" || ev.Env != "old" || ev.Places != nil {
		t.Errorf("it names %+v and %+v", ev.Place(), ev.Places)
	}
}

func TestAfterItIsGone(t *testing.T) {
	o := estate(t)
	for _, scope := range []store.AggScope{{Envs: []string{"old"}}, {Envs: []string{"qa"}}, {Clusters: []string{"eks-old"}}, {Clusters: []string{"eks-tools"}}} {
		o.markGone(scope, 100)
		if _, got := o.gone(scope); got != "" {
			t.Errorf("%+v: still there: %s", scope, got)
		}
	}
	o.age()

	m, err := VersionMatrix(t.Context(), o.st, o.resolver(), nil, time.Time{}, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(m.Envs, "old") || !slices.Contains(m.Envs, "prod") {
		t.Errorf("environments: %v", m.Envs)
	}
	o.cleanUp(99)
	if left := strings.Join(o.titles(), "\n"); strings.Contains(left, "old") {
		t.Errorf("cleaning up leaves\n%s", left)
	}
}

func TestOverdueAfterItIsGone(t *testing.T) {
	h := newHistory(t)
	for at := 400.0; at >= 48; at -= 6 {
		h.deploy("api", "old", fmt.Sprintf("%07d", int(at)), at, on("eks-old"))
	}
	h.deploy("web", "prod", "bbbbbbb", 300, on("eks-prod")) // never in old
	h.promote("api", "old", "fff1111", "ddd1111", 20)
	h.promote("web", "old", "fff2222", "ddd2222", 20)
	expect(t, h.overdue(), "not_deployed api", "not_deployed web", "quiet flux")
	h.deploy("api", "prod", "aaaaaaa", 30, on("eks-prod"))
	h.markGone(store.AggScope{Envs: []string{"old"}}, 10)
	expect(t, h.overdue())

	// Some services of an environment that lasts.
	for _, svc := range []string{"api", "web", "jobs"} {
		h.deploy(svc, "qa", "aaaaaaa", 60)
		h.promote(svc, "qa", "fff333"+svc[:1], "ddd3333", 20)
	}
	h.markGone(store.AggScope{Envs: []string{"qa"}, Services: []string{"api", "web"}}, 10)
	expect(t, h.overdue(), "not_deployed jobs")
}

func TestWhereAfterItIsGone(t *testing.T) {
	o := estate(t)
	o.markGone(store.AggScope{Envs: []string{"old"}}, 100)
	r, err := Where(t.Context(), o.st, resolver(t), "aaaaaaa", model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range r.Envs {
		got[e.Env] = e.Removed != nil
	}
	if !got["old"] || got["prod"] {
		t.Errorf("removed: %v", got)
	}
}
