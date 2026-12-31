package query

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

func doraStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func ingestEv(t *testing.T, st *store.Store, ev *model.Event) {
	t.Helper()
	ev.ID = model.NewID()
	if ev.IngestedAt.IsZero() {
		ev.IngestedAt = ev.TS
	}
	if ev.Status == "" {
		ev.Status = model.StatusSucceeded
	}
	if ev.Title == "" {
		ev.Title = ev.DedupKey
	}
	if _, _, err := st.Ingest(context.Background(), ev); err != nil {
		t.Fatalf("ingest %s: %v", ev.DedupKey, err)
	}
}

func doraGroup(groups []DORAGroup, key string) *DORAGroup {
	for i := range groups {
		if groups[i].Key == key {
			return &groups[i]
		}
	}
	return nil
}

func TestDORA(t *testing.T) {
	st := doraStore(t)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ms := func(v int64) *int64 { return &v }
	dep := model.SourceGeneric

	// prod (owner platform): 3 deploys — one failed, one clean-then-alerted,
	// one clean. staging (owner data): 1 clean deploy.
	ingestEv(t, st, &model.Event{DedupKey: "d1", Source: dep, Kind: model.KindDeploy, Env: "prod", Owner: "platform", Service: "api", TS: base})
	ingestEv(t, st, &model.Event{DedupKey: "d2", Source: dep, Kind: model.KindDeploy, Env: "prod", Owner: "platform", Service: "api", TS: base.Add(time.Hour), Status: model.StatusFailed})
	ingestEv(t, st, &model.Event{DedupKey: "d3", Source: dep, Kind: model.KindDeploy, Env: "prod", Owner: "platform", Service: "api", TS: base.Add(2 * time.Hour)})
	ingestEv(t, st, &model.Event{DedupKey: "s1", Source: dep, Kind: model.KindDeploy, Env: "staging", Owner: "data", Service: "worker", TS: base.Add(3 * time.Hour)})

	// An alert that began 10m after d3 in prod and lasted 30m (its ts is when it
	// ended) → makes d3 a failure; 30-min MTTR.
	ingestEv(t, st, &model.Event{DedupKey: "a1", Source: model.SourceAlertmanager, Kind: model.KindAlert, Env: "prod", Owner: "platform", TS: base.Add(2*time.Hour + 40*time.Minute), DurationMS: ms(30 * 60 * 1000)})

	r, err := DORA(context.Background(), st, resolver(t), DORAInput{Since: base.Add(-time.Hour), Until: base.Add(4 * time.Hour), Window: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	// prod: 3 deploys, 2 failures (d2 failed outright, d3 alert-followed) → CFR 2/3.
	prod := doraGroup(r.ByEnv, "prod")
	if prod == nil || prod.Deploys != 3 || prod.Failures != 2 {
		t.Fatalf("prod = %+v, want 3 deploys / 2 failures", prod)
	}
	if prod.ChangeFailureRate < 0.66 || prod.ChangeFailureRate > 0.67 {
		t.Errorf("prod CFR = %v, want ~0.667", prod.ChangeFailureRate)
	}
	if prod.MTTRSeconds == nil || *prod.MTTRSeconds != 1800 {
		t.Errorf("prod MTTR = %v, want 1800s", prod.MTTRSeconds)
	}

	// staging: 1 clean deploy, no failures, no incidents.
	stg := doraGroup(r.ByEnv, "staging")
	if stg == nil || stg.Deploys != 1 || stg.Failures != 0 || stg.MTTRSeconds != nil {
		t.Errorf("staging = %+v, want 1 deploy / 0 failures / no MTTR", stg)
	}

	// owner grouping mirrors env here.
	if plat := doraGroup(r.ByOwner, "platform"); plat == nil || plat.Failures != 2 {
		t.Errorf("owner platform = %+v, want 2 failures", plat)
	}

	// What staging does says nothing about prod.
	if r.Env != "prod" || r.Overall.Deploys != 3 || r.Overall.Failures != 2 || r.Overall.Incidents != 1 {
		t.Errorf("overall = %+v of %q, want 3 deploys / 2 failures / 1 incident of prod", r.Overall, r.Env)
	}
	if data := doraGroup(r.ByOwner, "data"); data != nil {
		t.Errorf("owner data = %+v, but it deployed nothing to prod", data)
	}
	if r.WindowSeconds != 3600 {
		t.Errorf("window = %d, want 3600", r.WindowSeconds)
	}
}

// A deploy just outside the failure window is not attributed the later alert.
func TestDORAWindowBoundary(t *testing.T) {
	st := doraStore(t)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	ingestEv(t, st, &model.Event{DedupKey: "d", Source: model.SourceGeneric, Kind: model.KindDeploy, Env: "prod", TS: base})
	// Alert 90 min later — outside a 60-min window.
	ingestEv(t, st, &model.Event{DedupKey: "a", Source: model.SourceAlertmanager, Kind: model.KindAlert, Env: "prod", TS: base.Add(90 * time.Minute)})

	r, err := DORA(context.Background(), st, resolver(t), DORAInput{Since: base.Add(-time.Hour), Until: base.Add(3 * time.Hour), Window: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if prod := doraGroup(r.ByEnv, "prod"); prod == nil || prod.Failures != 0 {
		t.Errorf("prod = %+v, want 0 failures (alert outside window)", prod)
	}
}

// An alert is one incident, so one deploy is to blame: the last of its own service, if it
// says which that is and if it was deployed.
func TestDORABlamesOneDeploy(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	lasted := (110 * time.Minute).Milliseconds()
	for name, tt := range map[string]struct {
		signal model.Event
		want   string // the owner of the deploy that failed
	}{
		"its service":                        {model.Event{Kind: model.KindAlert, Service: "api"}, "api-us"},
		"its service there":                  {model.Event{Kind: model.KindAlert, Service: "api", Cluster: "eu"}, "api-eu"},
		"its service, in other words":        {model.Event{Kind: model.KindAlert, Service: "api", Cluster: "eks-prod-1"}, "api-us"},
		"a service that wasn't deployed":     {model.Event{Kind: model.KindAlert, Service: "db"}, "web"},
		"no service":                         {model.Event{Kind: model.KindAlert}, "web"},
		"no service, but the cluster":        {model.Event{Kind: model.KindAlert, Cluster: "eu"}, "api-eu"},
		"its service on another cluster":     {model.Event{Kind: model.KindAlert, Service: "worker", Cluster: "eu"}, "worker"},
		"resolved after the period":          {model.Event{Kind: model.KindAlert, Service: "api", TS: base.Add(2 * time.Hour), DurationMS: &lasted}, "api-us"},
		"a rollback where it wasn't":         {model.Event{Kind: model.KindRollback, Service: "api", Cluster: "ap"}, ""},
		"a rollback":                         {model.Event{Kind: model.KindRollback, Service: "api", Cluster: "eu"}, "api-eu"},
		"a rollback of what wasn't deployed": {model.Event{Kind: model.KindRollback, Service: "db"}, ""},
		"a rollback of nobody knows what":    {model.Event{Kind: model.KindRollback}, "web"},
	} {
		t.Run(name, func(t *testing.T) {
			st := doraStore(t)
			for i, d := range []model.Event{
				{Service: "worker", Cluster: "us", Owner: "worker"},
				{Service: "api", Cluster: "eu", Owner: "api-eu"},
				{Service: "api", Cluster: "us", Owner: "api-us"},
				{Service: "web", Cluster: "us", Owner: "web"},
			} {
				d.DedupKey, d.Source, d.Kind, d.Env, d.TS = d.Owner, model.SourceGeneric, model.KindDeploy, "prod", base.Add(time.Duration(i)*time.Minute)
				ingestEv(t, st, &d)
			}
			s := tt.signal
			s.DedupKey, s.Source, s.Env = "signal", model.SourceGeneric, "prod"
			if s.TS.IsZero() {
				s.TS = base.Add(10 * time.Minute)
			}
			ingestEv(t, st, &s)
			r, err := DORA(t.Context(), st, resolver(t), DORAInput{Since: base.Add(-time.Hour), Until: base.Add(time.Hour), Window: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, g := range r.ByOwner {
				if g.Failures > 0 {
					got += g.Key
				}
			}
			if got != tt.want || r.Overall.Deploys != 4 {
				t.Errorf("%q failed, want %q; %+v", got, tt.want, r.Overall)
			}
		})
	}
}

// A resolved alert's ts is when it ended; what makes a deploy a failure is an
// alert that began after it.
func TestDORACountsAlertsFromWhenTheyBegan(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name          string
		began         time.Duration // relative to the deploy
		lasted        time.Duration
		until         time.Duration
		wantFailures  int
		wantIncidents int
	}{
		{"already firing before the deploy", -20 * time.Minute, 30 * time.Minute, 12 * time.Hour, 0, 1},
		{"outlasts the attribution window", 10 * time.Minute, 5 * time.Hour, 12 * time.Hour, 1, 1},
		{"resolves after the period ends", 10 * time.Minute, 5 * time.Hour, 2 * time.Hour, 1, 0},
		{"begins after the period ends", 40 * time.Minute, time.Hour, 30 * time.Minute, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := doraStore(t)
			ms := tc.lasted.Milliseconds()
			ingestEv(t, st, &model.Event{DedupKey: "d", Source: model.SourceGeneric, Kind: model.KindDeploy, Env: "prod", TS: base})
			ingestEv(t, st, &model.Event{DedupKey: "a", Source: model.SourceAlertmanager, Kind: model.KindAlert, Env: "prod", TS: base.Add(tc.began + tc.lasted), DurationMS: &ms})

			r, err := DORA(context.Background(), st, resolver(t), DORAInput{Since: base.Add(-time.Hour), Until: base.Add(tc.until), Window: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			if r.Overall.Failures != tc.wantFailures || r.Overall.Incidents != tc.wantIncidents {
				t.Errorf("failures = %d, incidents = %d; want %d and %d",
					r.Overall.Failures, r.Overall.Incidents, tc.wantFailures, tc.wantIncidents)
			}
		})
	}
}

// Somebody can end an alert without knowing when it ended. It still broke something, but
// nobody can say how long that took.
func TestDORAOfAnAlertEndedByHand(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		ended         time.Time
		wantIncidents int
	}{
		"nobody knows when": {},
		"with a time":       {base.Add(time.Hour), 1},
	} {
		t.Run(name, func(t *testing.T) {
			st := doraStore(t)
			ingestEv(t, st, &model.Event{DedupKey: "d", Source: model.SourceGeneric, Kind: model.KindDeploy, Env: "prod", TS: base})
			alert := &model.Event{DedupKey: "a", Source: model.SourceAlertmanager, Kind: model.KindAlert, Status: model.StatusStarted, Env: "prod", TS: base.Add(10 * time.Minute)}
			alert.EndByHand("ana", tc.ended)
			ingestEv(t, st, alert)

			r, err := DORA(context.Background(), st, resolver(t), DORAInput{Since: base.Add(-time.Hour), Until: base.Add(12 * time.Hour), Window: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			if r.Overall.Failures != 1 || r.Overall.Incidents != tc.wantIncidents || (r.Overall.MTTRSeconds != nil) != (tc.wantIncidents > 0) {
				t.Errorf("overall = %+v, want 1 failure and %d incidents", r.Overall, tc.wantIncidents)
			}
		})
	}
}

// A GitOps engine reports every commit it applies and every recovery. Only a version
// that the environment didn't have is a deployment.
func TestDORACountsNewVersions(t *testing.T) {
	const ok, failed = model.StatusSucceeded, model.StatusFailed
	type step struct {
		sha    string
		status model.Status
		at     float64 // hours before now; the period is the last five
	}
	image := func(o overlays) {
		o.bump("aaa1111", "api", "prod", 9, prodFile+"=1.0>1.1")
		o.bump("bbb2222", "api", "dev", 8, devFile+"=1.1>1.2")
		o.commit("ccc3333", 7)
		o.bump("ddd4444", "api", "prod", 3, prodFile+"=1.1>1.2")
	}
	nothing := func(overlays) {}
	for name, c := range map[string]struct {
		history                      func(overlays)
		steps                        []step
		deploys, failures, unchanged int
	}{
		"commits with one image":     {image, []step{{"aaa1111", ok, 4}, {"bbb2222", ok, 3.9}, {"ccc3333", ok, 3.8}}, 1, 0, 2},
		"it ran before the period":   {image, []step{{"aaa1111", ok, 8.9}, {"ccc3333", ok, 4}, {"ddd4444", ok, 2}}, 1, 0, 1},
		"another image":              {image, []step{{"ccc3333", ok, 4}, {"ddd4444", ok, 2}}, 2, 0, 0},
		"back to the image before":   {image, []step{{"ccc3333", ok, 4}, {"ddd4444", ok, 2}, {"ccc3333", ok, 1}}, 3, 0, 0},
		"a recovery":                 {nothing, []step{{"aaa1111", ok, 4}, {"aaa1111", failed, 2}, {"aaa1111", ok, 1}}, 1, 0, 2},
		"it broke soon after":        {nothing, []step{{"aaa1111", ok, 4}, {"aaa1111", failed, 3.9}, {"aaa1111", ok, 1}}, 1, 1, 2},
		"slow, but it is new":        {nothing, []step{{"aaa1111", ok, 4}, {"bbb2222", failed, 3}, {"bbb2222", ok, 2.9}}, 3, 1, 0},
		"it keeps failing":           {image, []step{{"ccc3333", ok, 4}, {"ddd4444", failed, 2}, {"ddd4444", failed, 1.9}}, 2, 1, 1},
		"commits, the image unknown": {nothing, []step{{"aaa1111", ok, 4}, {"bbb2222", ok, 3}}, 2, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			o := overlays{newHistory(t)}
			c.history(o)
			for _, s := range c.steps {
				o.deploy("api", "prod", s.sha, s.at, manifests(s.sha), func(e *model.Event) { e.Status = s.status })
			}
			r, err := DORA(t.Context(), o.st, resolver(t), DORAInput{Since: pnow.Add(-5 * time.Hour), Until: pnow})
			if err != nil {
				t.Fatal(err)
			}
			if m := r.Overall; m.Deploys != c.deploys || m.Failures != c.failures || m.Unchanged != c.unchanged {
				t.Errorf("%d deploys, %d failures, %d unchanged; want %d, %d, %d", m.Deploys, m.Failures, m.Unchanged, c.deploys, c.failures, c.unchanged)
			}
			if prod := doraGroup(r.ByEnv, "prod"); prod == nil || prod.Unchanged != c.unchanged {
				t.Errorf("prod: %+v", prod)
			}
		})
	}
}

// Somebody ran each of these, and clusters are deployed to one by one.
func TestDORACountsOtherDeploys(t *testing.T) {
	o := overlays{newHistory(t)}
	for i, source := range []model.Source{model.SourceHelm, model.SourceHelm, model.SourceFlux, model.SourceFlux} {
		o.deploy("api", "prod", "abc1234", 4-float64(i)/10, func(e *model.Event) { e.Source, e.Artifact = source, "api@1.0" })
	}
	for _, c := range []string{"eu", "us"} {
		o.deploy("web", "prod", "bbb2222", 2, manifests("bbb2222"), onCluster(c))
	}
	r, err := DORA(t.Context(), o.st, resolver(t), DORAInput{Since: pnow.Add(-5 * time.Hour), Until: pnow})
	if err != nil || r.Overall.Deploys != 6 || r.Overall.Unchanged != 0 {
		t.Errorf("%+v, %v; want 6 deploys", r.Overall, err)
	}
}

// Work in progress says nothing about how well a team ships.
func TestDORALeavesOutPreviews(t *testing.T) {
	st := doraStore(t)
	since, until := pnow.Add(-24*time.Hour), pnow
	for i, env := range []string{"prod", "pr-12", "feat-3-cart"} {
		status := model.StatusFailed
		if env == "prod" {
			status = model.StatusSucceeded
		}
		ingestEv(t, st, &model.Event{TS: pnow.Add(-time.Duration(i+1) * time.Hour), Kind: model.KindDeploy, Status: status, Env: env, Service: "shop", Ref: "abc1234", DedupKey: env, Source: model.SourceFlux})
	}
	previews := model.Previews{"pr-*", "feat-*"}
	r, err := DORA(t.Context(), st, resolver(t), DORAInput{Since: since, Until: until, Previews: previews})
	if err != nil || r.Overall.Deploys != 1 || r.Overall.Failures != 0 || len(r.ByEnv) != 1 {
		t.Errorf("%+v, %v", r, err)
	}
	// Unless somebody asks for one.
	r, err = DORA(t.Context(), st, resolver(t), DORAInput{Since: since, Until: until, Scope: store.AggScope{Envs: []string{"pr-12"}}, Previews: previews})
	if err != nil || r.Overall.Deploys != 1 || r.Overall.Failures != 1 {
		t.Errorf("%+v, %v", r, err)
	}
}

// Nobody knows how long that took to get there, so it is no lead time.
func TestLeadTimeLeavesOutWhatWasThere(t *testing.T) {
	st := doraStore(t)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	sha := "abc1234" + strings.Repeat("0", 33)
	ingestEv(t, st, &model.Event{DedupKey: "b", Source: model.SourceGitHub, Kind: model.KindBuild, Repo: "acme/api", Ref: sha, TS: base})
	for i, title := range []string{"Kustomization shop/api: already running", "Kustomization shop/api: Deployment api configured"} {
		ingestEv(t, st, &model.Event{DedupKey: title, Source: model.SourceFlux, Kind: model.KindDeploy, Env: []string{"dev", "prod"}[i], Service: "api", Artifact: "ghcr.io/acme/api:sha-abc1234", Title: title, TS: base.Add(time.Hour)})
	}
	r, err := DORA(t.Context(), st, resolver(t), DORAInput{Since: base.Add(-time.Hour), Until: base.Add(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.LeadTime) != 1 || r.LeadTime[0].Env != "prod" || r.Overall.Deploys != 1 {
		t.Errorf("%+v", r)
	}
}

// The headline is about the environment that changes head to, or the one asked for.
func TestDORAOfWhichEnv(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for name, tt := range map[string]struct {
		envs, order, scope []string
		env                string
		deploys            int
	}{
		"prod":                        {envs: []string{"dev", "prod", "prod", "staging"}, env: "prod", deploys: 2},
		"one that sounds like it":     {envs: []string{"dev", "prod-eu", "staging"}, env: "prod-eu", deploys: 1},
		"the last of env_order":       {envs: []string{"live", "lab", "prod"}, order: []string{"lab", "prod", "live"}, env: "live", deploys: 1},
		"without any that is known":   {envs: []string{"blue", "green"}, deploys: 2},
		"the only one":                {envs: []string{"blue", "blue"}, env: "blue", deploys: 2},
		"the one asked for":           {envs: []string{"dev", "prod", "staging"}, scope: []string{"staging"}, env: "staging", deploys: 1},
		"the last of those asked for": {envs: []string{"dev", "prod", "staging"}, scope: []string{"staging", "dev"}, env: "staging", deploys: 1},
		"not a preview":               {envs: []string{"blue", "pr-7"}, env: "blue", deploys: 1},
	} {
		t.Run(name, func(t *testing.T) {
			st := doraStore(t)
			for i, env := range tt.envs {
				ingestEv(t, st, &model.Event{DedupKey: fmt.Sprint(i), Source: model.SourceGeneric, Kind: model.KindDeploy, Env: env, Service: "api", TS: base.Add(time.Duration(i) * time.Minute)})
			}
			in := DORAInput{Since: base.Add(-time.Hour), Until: base.Add(time.Hour), Scope: store.AggScope{Envs: tt.scope}, EnvOrder: tt.order, Previews: model.DefaultPreviews}
			r, err := DORA(t.Context(), st, resolver(t), in)
			if err != nil || r.Env != tt.env || r.Overall.Deploys != tt.deploys {
				t.Fatalf("%q with %+v (%v), want %q with %d deploys", r.Env, r.Overall, err, tt.env, tt.deploys)
			}
			// Nothing happened there lately, which isn't a reason to talk about another.
			in.Since, in.Until = base.Add(2*time.Hour), base.Add(3*time.Hour)
			if r, err = DORA(t.Context(), st, resolver(t), in); err != nil || r.Env != tt.env || r.Overall.Deploys != 0 {
				t.Errorf("later: %q with %+v (%v), want %q without deploys", r.Env, r.Overall, err, tt.env)
			}
		})
	}
}
