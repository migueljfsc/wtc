package github

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/poll"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

func TestGoldenDeployments(t *testing.T) {
	at := func(s string) time.Time {
		ts, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	var live []restDeployment
	loadFixture(t, "deployments.json", &live)
	one := func(name string) (d restDeployment) { loadFixture(t, name, &d); return d }
	statuses := func(name string) (s []restDeploymentStatus) { loadFixture(t, name, &s); return s }
	replaced := slices.Insert(statuses("deployment_statuses_success.json"), 0, restDeploymentStatus{State: "inactive", CreatedAt: at("2027-01-01T09:00:00Z")})

	tests := map[string]struct {
		deployment restDeployment
		statuses   []restDeploymentStatus
		over       bool
		status     model.Status // "" = no deploy
		ts         string
		seconds    int64
		actor, key string
	}{
		"worked":         {live[0], statuses("deployment_statuses_success.json"), true, model.StatusSucceeded, "2026-12-31T21:08:22Z", 52, "migueljfsc", "8993539213"},
		"goes on":        {live[0], statuses("deployment_statuses_success.json")[1:], false, model.StatusStarted, "2026-12-31T21:07:30Z", 0, "migueljfsc", "8993539213"},
		"replaced since": {live[0], replaced, true, model.StatusSucceeded, "2026-12-31T21:08:22Z", 52, "migueljfsc", "8993539213"},
		"failed":         {one("deployment_failed.json"), statuses("deployment_statuses_failure.json"), true, model.StatusFailed, "2026-10-27T09:22:52Z", 67, "migueljfsc", "7354711345"},
		// Waiting for the approval took 41 of the 45 minutes.
		"approved":               {one("deployment_approved.json"), statuses("deployment_statuses_approved.json"), true, model.StatusSucceeded, "2026-12-16T21:46:01Z", 222, "octocat", "8613270940"},
		"waits for its approval": {one("deployment_approved.json"), statuses("deployment_statuses_approved.json")[3:], false, "", "", 0, "", ""},
		"queued":                 {one("deployment_approved.json"), statuses("deployment_statuses_approved.json")[2:], false, "", "", 0, "", ""},
		"rejected":               {one("deployment_rejected.json"), statuses("deployment_statuses_rejected.json"), true, "", "", 0, "", ""},
		"cancelled midway": {one("deployment_approved.json"), slices.Insert(statuses("deployment_statuses_approved.json")[1:], 0, restDeploymentStatus{State: "error", CreatedAt: at("2026-12-16T21:43:19Z")}),
			true, model.StatusFailed, "2026-12-16T21:43:19Z", 60, "octocat", "8613270940"},
		"a tool that only reports errors":       {live[0], []restDeploymentStatus{{State: "error", CreatedAt: at("2026-12-31T21:09:00Z")}}, true, model.StatusFailed, "2026-12-31T21:09:00Z", 0, "migueljfsc", "8993539213"},
		"just created":                          {live[0], nil, false, "", "", 0, "", ""},
		"so old that only its end is left":      {live[0], replaced[:1], true, "", "", 0, "", ""},
		"a state that GitHub may have some day": {live[0], []restDeploymentStatus{{State: "paused", CreatedAt: at("2026-12-31T21:09:00Z")}}, false, "", "", 0, "", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			ef, over := normalizeDeployment("acme/shop", tt.deployment, tt.statuses, "Deploy shop", testNow)
			if over != tt.over {
				t.Errorf("over = %v", over)
			}
			if tt.status == "" {
				if ef != nil {
					t.Fatalf("a deploy: %+v", ef.Event)
				}
				return
			}
			if ef == nil {
				t.Fatal("no deploy")
			}
			ev, facts := ef.Event, ef.Facts
			if err := ev.Validate(); err != nil {
				t.Errorf("validate: %v", err)
			}
			if ev.Kind != model.KindDeploy || ev.Source != model.SourceGitHub || ev.Status != tt.status || !ev.TS.Equal(at(tt.ts)) {
				t.Errorf("%s %s %s at %s", ev.Source, ev.Kind, ev.Status, ev.TS)
			}
			if took := ev.DurationMS; (took == nil) != (tt.seconds == 0) || took != nil && *took != 1000*tt.seconds {
				t.Errorf("duration = %v, want %d s", took, tt.seconds)
			}
			if ev.Actor != tt.actor || ev.Ref != tt.deployment.SHA || ev.DedupKey != "gh:deployment:acme/shop:"+tt.key || ev.Title != "deploy to "+tt.deployment.Environment {
				t.Errorf("actor %q, ref %q, key %q, title %q", ev.Actor, ev.Ref, ev.DedupKey, ev.Title)
			}
			want := normalize.Facts{Source: "github", Repo: "acme/shop", Branch: tt.deployment.Ref, Event: "deployment", Workflow: "Deploy shop", Actor: tt.actor, Environment: tt.deployment.Environment, Reason: facts.Reason, PathsTruncated: true}
			if fmt.Sprint(facts) != fmt.Sprint(want) {
				t.Errorf("facts = %+v\nwant    %+v", facts, want)
			}
		})
	}
}

func TestDeploymentSaysWhatItIs(t *testing.T) {
	status := restDeploymentStatus{State: "success", CreatedAt: testNow, TargetURL: "https://ci.example.com/7", EnvironmentURL: "https://shop.example.com"}
	d := restDeployment{ID: 1, Task: "deploy:workers", Environment: "prod-eu", SHA: "2488e5eed3c406a5aa3bad3bc537ffb0c4fe348c"}
	ef, _ := normalizeDeployment("acme/shop", d, []restDeploymentStatus{status}, "", testNow)
	if ef.Event.Title != "deploy:workers to prod-eu" || ef.Event.URL != "https://ci.example.com/7" {
		t.Errorf("%q, %q", ef.Event.Title, ef.Event.URL)
	}
	status.TargetURL = ""
	if ef, _ = normalizeDeployment("acme/shop", d, []restDeploymentStatus{status}, "", testNow); ef.Event.URL != "https://shop.example.com" {
		t.Errorf("url = %q", ef.Event.URL)
	}
}

// The webhook makes the same of a deployment as the poller does.
func TestGoldenWebhookDeploymentStatus(t *testing.T) {
	for file, want := range map[string]model.Status{"deployment_status_in_progress.json": model.StatusStarted, "deployment_status_success.json": model.StatusSucceeded} {
		efs, err := ParseWebhook("deployment_status", readWebhook(t, file), testNow)
		if err != nil || len(efs) != 1 {
			t.Fatalf("%s: %d events, %v", file, len(efs), err)
		}
		ev, facts := efs[0].Event, efs[0].Facts
		if ev.Status != want || ev.DedupKey != "gh:deployment:migueljfsc/wtc:8993539213" || ev.Title != "deploy to live-demo" ||
			ev.URL != "https://github.com/migueljfsc/wtc/actions/runs/53038469565/job/164231791608" {
			t.Errorf("%s: %+v", file, ev)
		}
		if facts.Environment != "live-demo" || facts.Branch != "main" || facts.Workflow != "live-demo" || facts.Repo != "migueljfsc/wtc" {
			t.Errorf("%s: %+v", file, facts)
		}
	}
	// Deployed by something other than a workflow.
	efs, err := ParseWebhook("deployment_status", []byte(`{"deployment_status":{"state":"success","created_at":"2026-12-31T21:08:22Z"},"deployment":{"id":1,"task":"deploy","environment":"x","sha":"2488e5e"},"workflow_run":null,"repository":{"full_name":"acme/api"}}`), testNow)
	if err != nil || len(efs) != 1 || efs[0].Facts.Workflow != "" {
		t.Errorf("%+v, %v", efs, err)
	}
	if efs, err := ParseWebhook("deployment_status", []byte(`{"deployment_status":{"state":"queued"},"deployment":{"id":1}}`), testNow); err != nil || len(efs) != 0 {
		t.Errorf("queued: %+v, %v", efs, err)
	}
	if _, err := ParseWebhook("deployment_status", []byte(`{`), testNow); err == nil {
		t.Error("no error for half a payload")
	}
}

// deploy adds a deployment in front of the others, and what happened to it, oldest first.
func (g *pagedGitHub) deploy(id int, environment, branch string, created time.Time, states ...string) {
	g.deployments = slices.Insert(g.deployments, 0, map[string]any{
		"id": id, "task": "deploy", "environment": environment, "ref": branch, "sha": sha(id), "creator": map[string]any{"login": "ana"},
		"created_at": stamp(created), "updated_at": stamp(created),
	})
	for i, state := range states {
		g.goesOn(id, state, created.Add(time.Duration(i+1)*time.Second))
	}
}

func (g *pagedGitHub) goesOn(id int, state string, at time.Time) {
	if g.statuses == nil {
		g.statuses = map[string][]map[string]any{}
	}
	key := fmt.Sprint(id)
	g.statuses[key] = slices.Insert(g.statuses[key], 0, map[string]any{
		"state": state, "created_at": stamp(at), "log_url": fmt.Sprintf("https://github.com/%s/actions/runs/%d/job/1", pagedRepo, id),
	})
	for _, d := range g.deployments {
		if d["id"] == id {
			d["updated_at"] = stamp(at)
		}
	}
}

func (g *pagedGitHub) deployPoller(t *testing.T, rules ...normalize.Rule) (*Poller, *store.Store) {
	t.Helper()
	p, st := g.poller(t)
	setRules(t, p, rules...)
	return p, st
}

func setRules(t *testing.T, p *Poller, rules ...normalize.Rule) {
	t.Helper()
	engine, err := normalize.NewEngine(rules)
	if err != nil {
		t.Fatal(err)
	}
	p.Engine.Swap(engine)
}

func environment(name, env string) normalize.Rule {
	return normalize.Rule{Match: normalize.RuleMatch{Environment: name}, Set: normalize.RuleSet{Env: env, Service: "api"}}
}

// deploys lists what the ledger knows, by the number of the deployment.
func deploys(t *testing.T, st *store.Store) string {
	t.Helper()
	found, _, err := st.ListEvents(context.Background(), store.Filter{Kinds: []string{string(model.KindDeploy)}, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range found {
		out = append(out, strings.TrimPrefix(e.DedupKey, "gh:deployment:"+pagedRepo+":")+" "+string(e.Status)+" in "+e.Env)
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// A deployment to an environment that no rule names costs no request and is no deploy.
func TestPollerReadsDeploymentsOnlyForRules(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{}
	g.deploy(1, "npm-publish", "main", now.Add(-50*time.Minute), "in_progress", "success")
	g.deploy(2, "production", "main", now.Add(-40*time.Minute), "in_progress", "success")
	p, st := g.deployPoller(t)
	if paid := g.sweeps(p); strings.Contains(paid, "deployments") {
		t.Errorf("without a rule: paid for %s", paid)
	}
	if got := deploys(t, st); got != "" {
		t.Errorf("without a rule: %s", got)
	}

	setRules(t, p, environment("production", "prod"))
	if paid := g.sweeps(p); paid != "/deployments /deployments/2/statuses /actions/runs/2" {
		t.Errorf("with a rule: paid for %s", paid)
	}
	if got := deploys(t, st); got != "2 succeeded in prod" {
		t.Errorf("with a rule: %s", got)
	}
	g.sweeps(p) // begins later, now that there is one
	if paid := g.sweeps(p); paid != "" {
		t.Errorf("nothing changed, but paid for %s", paid)
	}

	g.deploy(3, "production", "main", now.Add(-time.Minute), "in_progress")
	g.goesOn(2, "inactive", now) // GitHub says so of the one before
	g.sweeps(p)
	if got := deploys(t, st); got != "2 succeeded in prod, 3 started in prod" {
		t.Errorf("the next one: %s", got)
	}
}

// A rule can tell what a pull request or another workflow does to the same environment.
func TestPollerAsksTheRulesAboutADeployment(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{}
	g.deploy(1, "production", "main", now.Add(-50*time.Minute), "success")
	g.deploy(2, "production", "fix", now.Add(-45*time.Minute), "success")
	g.deploy(3, "admin", "main", now.Add(-40*time.Minute), "success")
	g.deploy(4, "admin", "main", now.Add(-35*time.Minute), "success")
	main, admin := environment("production", "prod"), environment("admin", "prod")
	main.Match.Branch, admin.Match.Workflow = "main", "deploy-4"
	p, st := g.deployPoller(t, main, admin)
	p.Sweep(t.Context())
	if got := deploys(t, st); got != "1 succeeded in prod, 4 succeeded in prod" {
		t.Errorf("deploys: %s", got)
	}
	g.deploy(5, "production", "main", now.Add(-time.Minute), "success")
	if paid := g.sweeps(p); paid != "/deployments /deployments/5/statuses /actions/runs/5" {
		t.Errorf("read the others again: paid for %s", paid)
	}

	// Nobody has to follow one that no rule is about.
	g.deploy(6, "admin", "main", now.Add(-30*time.Second), "in_progress")
	g.sweeps(p)
	g.goesOn(6, "in_progress", now)
	if paid := g.sweeps(p); paid != "/deployments" {
		t.Errorf("followed one that is no deploy: paid for %s", paid)
	}
}

// A deployment can wait for days before it begins, while others go on.
func TestPollerWaitsForADeployment(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{}
	g.deploy(1, "production", "main", now.Add(-72*time.Hour), "waiting")
	g.deploy(2, "production", "main", now.Add(-71*time.Hour), "waiting")
	p, st := g.deployPoller(t, environment("production", "prod"), environment("preview-*", "preview"))
	p.Sweep(t.Context())
	if got := deploys(t, st); got != "" {
		t.Errorf("not begun: %s", got)
	}
	for i := range 2 * poll.PerPage { // over two days, so the list doesn't have to be read to its end
		g.deploy(10+i, fmt.Sprintf("preview-%d", i), "fix", now.Add(-60*time.Hour+time.Duration(i)*15*time.Minute), "success")
	}
	p.Sweep(t.Context())
	p.Sweep(t.Context())
	setRules(t, p, environment("production", "prod"), environment("preview-*", "preview")) // edited, but the same
	p.Sweep(t.Context())
	if paid := g.sweeps(p); paid != "" {
		t.Errorf("nothing changed, but paid for %s", paid)
	}

	g.goesOn(1, "in_progress", now.Add(-time.Minute))
	g.goesOn(2, "error", now.Add(-time.Minute)) // rejected
	p.Sweep(t.Context())
	if got := strings.Split(deploys(t, st), ", ")[0]; got != "1 started in prod" {
		t.Errorf("begun: %s", got)
	}
	g.goesOn(1, "success", now)
	if paid := g.sweeps(p); paid != "/deployments/1/statuses /deployments/1 /actions/runs/1" {
		t.Errorf("it ended: paid for %s", paid)
	}
	got := strings.Split(deploys(t, st), ", ")
	if got[0] != "1 succeeded in prod" || len(got) != 1+2*poll.PerPage {
		t.Errorf("%d deploys, the first is %s", len(got), got[0])
	}
}

// One that goes on is asked about by itself, and not with every change of the list.
func TestPollerAsksOnceAboutADeployment(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{}
	g.deploy(1, "production", "main", now.Add(-10*time.Minute), "in_progress")
	p, _ := g.deployPoller(t, environment("production", "prod"))
	p.Sweep(t.Context())
	p.Sweep(t.Context())
	g.deploy(2, "production", "main", now.Add(-5*time.Minute), "in_progress")
	if paid := g.sweeps(p); paid != "/deployments /deployments/2/statuses /actions/runs/2" {
		t.Errorf("paid for %s", paid)
	}

	g.deployments = nil // somebody deleted them
	p.Status = poll.NewStatus()
	p.Sweep(t.Context())
	if h := p.Status.Health(); len(h[0].Repos) != 0 || len(p.deployments[pagedRepo].open) != 0 {
		t.Errorf("deleted: %+v, still open: %v", h, p.deployments[pagedRepo].open)
	}
}

// A sweep that fails halfway loses nothing, and the next one goes on from there.
func TestPollerGoesOnWithDeploymentsAfterAFailure(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{}
	g.deploy(1, "production", "main", now.Add(-30*time.Minute), "success")
	g.deploy(2, "production", "main", now.Add(-20*time.Minute), "in_progress")
	g.deploy(3, "production", "main", now.Add(-10*time.Minute), "success")
	p, st := g.deployPoller(t, environment("production", "prod"))
	next, broken := g.count.next, "/deployments/1/statuses"
	g.count.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken != "" && strings.HasSuffix(r.URL.Path, broken) {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		next.ServeHTTP(w, r)
	})
	p.Sweep(t.Context())
	if got := deploys(t, st); got != "2 started in prod, 3 succeeded in prod" {
		t.Errorf("before it works: %s", got)
	}
	broken = ""
	if paid := g.sweeps(p); paid != "/deployments /deployments/1/statuses /actions/runs/1" { // at a limit, all of it would never end
		t.Errorf("once it works: paid for %s", paid)
	}
	if got := deploys(t, st); got != "1 succeeded in prod, 2 started in prod, 3 succeeded in prod" {
		t.Errorf("once it works: %s", got)
	}

	g.goesOn(2, "success", now)
	broken = "/actions/runs/2"
	p.Sweep(t.Context())
	broken = ""
	p.Sweep(t.Context())
	if got := deploys(t, st); got != "1 succeeded in prod, 2 succeeded in prod, 3 succeeded in prod" {
		t.Errorf("once it ended: %s", got)
	}
}

// A tool can forget to end a deployment, or to begin it.
func TestPollerGivesUpOnADeployment(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{}
	g.deploy(1, "production", "main", now.Add(-29*24*time.Hour), "pending")
	p, _ := g.deployPoller(t, environment("production", "prod"))
	p.Sweep(t.Context())
	open := p.deployments[pagedRepo].open
	if len(open) != 1 {
		t.Fatalf("open: %v", open)
	}
	open[1] = openDeployment{created: now.Add(-36 * 24 * time.Hour)}
	if p.Sweep(t.Context()); len(open) != 0 {
		t.Errorf("open: %v", open)
	}
}

func TestPollerStopsAtOldDeployments(t *testing.T) {
	g := &pagedGitHub{}
	for i := range 3 * poll.PerPage {
		g.deploy(i+1, "production", "main", time.Now().Add(-80*24*time.Hour+time.Duration(i)*time.Hour), "success")
	}
	p, st := g.deployPoller(t, environment("production", "prod"))
	if paid := g.sweeps(p); !strings.HasSuffix(paid, " /deployments") || strings.Count(paid, "deployments") != 1 {
		t.Errorf("paid for %s", paid)
	}
	if got := deploys(t, st); got != "" {
		t.Errorf("deploys: %s", got)
	}
}

// After a restart, only the ledger knows which ones were going on.
func TestPollerEndsADeploymentAfterARestart(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{}
	g.deploy(4, "production", "main", now.Add(-20*time.Hour), "success")
	g.deploy(1, "production", "main", now.Add(-5*time.Hour), "in_progress")
	g.deploy(2, "production", "main", now.Add(-time.Hour), "success")
	p, st := g.deployPoller(t, environment("production", "prod"))
	p.Sweep(t.Context())
	p.Sweep(t.Context())

	g.goesOn(1, "failure", now)
	g.deployments[1]["updated_at"] = stamp(now.Add(-5 * time.Hour)) // as if many others came after it
	p.deployments = nil
	if paid := g.sweeps(p); strings.Contains(paid, "/deployments/4/") {
		t.Errorf("read an old one again: paid for %s", paid)
	}
	if got := deploys(t, st); got != "1 failed in prod, 2 succeeded in prod, 4 succeeded in prod" {
		t.Errorf("deploys: %s", got)
	}

	// The list still has one that waited until then.
	g.deploy(3, "production", "main", now.Add(-6*time.Hour), "waiting")
	p.Sweep(t.Context())
	p.deployments = nil
	g.goesOn(3, "in_progress", now.Add(-time.Minute))
	p.Sweep(t.Context())
	if got := deploys(t, st); got != "1 failed in prod, 2 succeeded in prod, 3 started in prod, 4 succeeded in prod" {
		t.Errorf("deploys: %s", got)
	}
}

// Another rule can name one that was read before it, so the latest ones are read again.
func TestPollerReadsDeploymentsAgainForAnotherRule(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{}
	g.deploy(1, "staging", "main", now.Add(-9*time.Hour), "success")
	g.deploy(2, "production", "main", now.Add(-time.Minute), "success")
	p, st := g.deployPoller(t, environment("production", "prod"))
	p.Sweep(t.Context())
	p.Sweep(t.Context())
	setRules(t, p, environment("production", "prod"), environment("staging", "stg"))
	p.Sweep(t.Context())
	if got := deploys(t, st); got != "1 succeeded in stg, 2 succeeded in prod" {
		t.Errorf("deploys: %s", got)
	}
}

func TestPollerReadsDeploymentsAgainForAnotherBranch(t *testing.T) {
	g := &pagedGitHub{}
	g.deploy(1, "production", "main", time.Now().Add(-time.Minute), "success")
	release := environment("production", "prod")
	release.Match.Branch = "release"
	p, st := g.deployPoller(t, release)
	p.Sweep(t.Context())
	setRules(t, p, environment("production", "prod"))
	p.Sweep(t.Context())
	if got := deploys(t, st); got != "1 succeeded in prod" {
		t.Errorf("deploys: %s", got)
	}
}

// A token without the permission only misses the deployments, and doctor says so.
func TestPollerWithoutAccessToDeployments(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	g := &pagedGitHub{commits: []map[string]any{commit(1, now.Add(-20*time.Minute))}}
	p, st := g.deployPoller(t, environment("production", "prod"))
	next := g.count.next
	g.count.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/deployments") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"Resource not accessible by personal access token"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
	p.Status = poll.NewStatus()
	p.Sweep(t.Context())
	if n := countKind(t, st, model.KindPush); n != 1 {
		t.Errorf("%d commits, want 1", n)
	}
	if h := p.Status.Health(); len(h) != 1 || !slices.Equal(h[0].Repos, []string{pagedRepo}) || !strings.Contains(h[0].Error, "/deployments") {
		t.Errorf("health: %+v", h)
	}
}
