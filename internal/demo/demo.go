// Package demo makes up a week of change events: what `wtc demo` seeds and what
// the live demo runs on.
package demo

import (
	"fmt"
	"hash/fnv"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
)

// services are the fictional microservices the seed data revolves around.
var services = []string{"api", "web", "worker"}

// actors rotate as the humans opening staging/prod promotion PRs.
var actors = []string{"alice", "bob", "carol"}

// commits are the changes each service ships, oldest first. A longer history
// goes round again, numbered, so titles stay unique.
var commits = map[string][]string{
	"api": {
		"feat: paginate the orders endpoint", "fix: close idle database connections",
		"feat: accept gift card payments", "perf: cache product lookups",
		"fix: retry webhook deliveries", "feat: rate limit by API key",
		"fix: round tax per line item",
	},
	"web": {
		"feat: remember the last delivery address", "fix: keep filters when going back",
		"feat: show stock on product cards", "chore: upgrade the router",
		"fix: focus the first invalid field", "feat: dark theme",
		"perf: load product images lazily",
	},
	"worker": {
		"feat: resize images in parallel", "fix: skip duplicate invoices",
		"feat: send receipts as PDF", "fix: release locks on shutdown",
		"perf: batch inventory updates", "fix: back off when the queue is full",
		"feat: retry failed exports",
	},
	"catalog":  {"feat: sort products by rating"},
	"checkout": {"feat: add express checkout"},
}

// migrations are the files of the changes that bring one.
var migrations = map[string]string{
	"feat: rate limit by API key":  "migrations/00042_add_api_key_limits.sql",
	"fix: round tax per line item": "migrations/00043_add_line_item_tax.sql",
}

func commit(svc string, n int) string {
	list := commits[svc]
	if n < len(list) {
		return list[n]
	}
	return fmt.Sprintf("%s (part %d)", list[n%len(list)], n/len(list)+1)
}

// lag spreads a delay over [lo, hi), the same way every time.
func lag(svc string, n int, lo, hi time.Duration) time.Duration {
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%s|%d", svc, n)
	return lo + time.Duration(h.Sum32()%1000)*(hi-lo)/1000
}

// Events returns a deterministic (given now/days/run) set of generic
// ingest requests spanning the last `days`, plus one example sha that reached
// prod (handy for a `wtc where` hint). run namespaces the dedup keys so repeat
// invocations accumulate instead of colliding.
//
// Sources are limited to those /ingest/generic accepts (generic, helm, manual);
// github/flux/alertmanager are reserved for their own ingest paths.
func Events(now time.Time, days int, run string) ([]generic.Request, string) {
	var reqs []generic.Request
	var exampleSHA string

	// emit appends a deploy only if it is already in the past — the newest
	// release's later stages (prod) fall in the future and are naturally
	// skipped, giving `wtc diff staging prod` real drift to show.
	emit := func(svc, env, sha, short, artifact string, ts time.Time, actor string, status model.Status) bool {
		if ts.After(now) {
			return false
		}
		d := deploy(run, svc, env, sha, short, artifact, ts, actor)
		if d.Status = string(status); status == model.StatusFailed {
			d.Details = map[string]any{"message": fmt.Sprintf("health check failed after 5m0s: timeout waiting for: [Deployment/%s/%s status: 'InProgress']\n"+
				"pod %s-6f9c7d8b5-x2k4q: CrashLoopBackOff, last log line: missing environment variable QUEUE_URL", env, svc, svc)}
		}
		reqs = append(reqs, d)
		return true
	}
	lastProd := map[string]time.Time{} // newest prod deploy per service

	for si, svc := range services {
		for r := 0; r < days; r++ {
			ageDays := days - 1 - r // r == days-1 → newest release
			// Build ~6h before its release slot so the newest release's build
			// and early deploys are already in the past; stagger services so a
			// day's releases don't share a timestamp.
			bt := now.
				Add(-time.Duration(ageDays) * 24 * time.Hour).
				Add(-6 * time.Hour).
				Add(-time.Duration(si) * 97 * time.Minute)
			sha := fakeSHA(run, svc, r)
			short := sha[:7]
			artifact := fmt.Sprintf("ghcr.io/acme/%s:sha-%s", svc, short)

			// Every 7th build fails — but never the newest release, so the
			// tip of each service always has a clean pipeline to inspect.
			failed := (si+r)%7 == 6 && ageDays != 0

			reqs = append(reqs, merge(run, svc, sha, commit(svc, r), 201+3*r+si, bt.Add(-4*time.Minute), actors[(r+2*si)%len(actors)]))
			reqs = append(reqs, request(run, "build", svc, bt, generic.Request{
				Source:   string(model.SourceGeneric),
				Kind:     string(model.KindBuild),
				Status:   statusIf(failed),
				Service:  svc,
				Repo:     repoOf(svc),
				Actor:    "ci-bot",
				Ref:      sha,
				Artifact: artifact,
				Title:    commit(svc, r),
				URL:      fmt.Sprintf("https://ci.acme.dev/%s/runs/%d", svc, r+1),
			}))
			if failed {
				continue // failed build never promotes
			}

			// dev auto-reconciles minutes after the build; staging a few hours
			// later (human merge); prod lags most of a day.
			emit(svc, "dev", sha, short, artifact, bt.Add(8*time.Minute), "flux-bot", model.StatusSucceeded)
			staged := bt.Add(lag(svc, r, 90*time.Minute, 4*time.Hour))
			by := actors[(r+si)%len(actors)]
			if svc == "web" && ageDays == 3 {
				// A rollout that failed, then went through on the second try.
				emit(svc, "staging", sha, short, artifact, staged.Add(-40*time.Minute), by, model.StatusFailed)
			}
			emit(svc, "staging", sha, short, artifact, staged, by, model.StatusSucceeded)
			prod := staged.Add(lag(svc, r+days, 7*time.Hour, 18*time.Hour))
			by = actors[(r+si+1)%len(actors)]
			if prod.Before(now) {
				merged := prod.Add(-time.Duration(3+r%3) * time.Minute)
				reqs = append(reqs, promotion(run, svc, "prod", sha, 401+3*r+si, merged, by))
			}
			if svc == "worker" && ageDays == 1 {
				// One that is stuck: nothing newer has reached prod yet.
				emit(svc, "prod", sha, short, artifact, prod, by, model.StatusFailed)
				continue
			}
			if emit(svc, "prod", sha, short, artifact, prod, by, model.StatusSucceeded) {
				lastProd[svc] = prod
				if svc == "api" {
					exampleSHA = sha // most-recent api release that reached prod
				}
			}
		}
	}

	// A promotion that was merged but never arrived.
	stuck := fakeSHA(run, "web", days-1)
	reqs = append(reqs, promotion(run, "web", "prod", stuck, 431, now.Add(-2*time.Hour), "carol"))

	// Two previews of pull requests in the last couple of days.
	reqs = append(reqs,
		deploy(run, "api", "pr-501", fakeSHA(run, "api-pr", 501), fakeSHA(run, "api-pr", 501)[:7],
			"ghcr.io/acme/api:pr-501", now.Add(-30*time.Hour), "alice"),
		deploy(run, "web", "pr-502", fakeSHA(run, "web-pr", 502), fakeSHA(run, "web-pr", 502)[:7],
			"ghcr.io/acme/web:pr-502", now.Add(-6*time.Hour), "bob"),
	)

	// The monorepo case the `repo` facet exists for.
	reqs = append(reqs, monorepoEvents(now, run)...)

	// A hand-recorded change and a config bump — not everything flows through CI.
	reqs = append(reqs,
		request(run, "manual", "prod", now.Add(-46*time.Hour), generic.Request{
			Source: string(model.SourceManual),
			Kind:   string(model.KindManual),
			Status: string(model.StatusSucceeded),
			Env:    "prod",
			Actor:  "carol",
			Title:  "rotated production database credentials",
		}),
		request(run, "config", "prod", now.Add(-70*time.Hour), generic.Request{
			Source:  string(model.SourceGeneric),
			Kind:    string(model.KindConfigChange),
			Status:  string(model.StatusSucceeded),
			Env:     "prod",
			Service: "api",
			Actor:   "alice",
			Title:   "raise api memory limit 512Mi → 768Mi",
		}),
	)

	// The migration that api's last release to prod needed.
	if at, ok := lastProd["api"]; ok {
		took := int64(4200)
		reqs = append(reqs, request(run, "schema", "prod", at.Add(-3*time.Minute), generic.Request{
			Source:     string(model.SourceGeneric),
			Kind:       string(model.KindSchemaChange),
			Status:     string(model.StatusSucceeded),
			Env:        "prod",
			Service:    "api",
			Title:      "goose up: 00042_add_api_key_limits.sql",
			DurationMS: &took,
			Details:    map[string]any{"exit_code": 0, "changes": []string{"00042_add_api_key_limits.sql"}},
		}))
	}

	// An alert that came and went after a worker deploy.
	lasted := 42 * time.Minute
	resolved := lastProd["worker"].Add(15*time.Minute + lasted)
	if _, ok := lastProd["worker"]; ok && resolved.Before(now) {
		ms := lasted.Milliseconds()
		reqs = append(reqs, request(run, "alert", "worker", resolved, generic.Request{
			Source:     string(model.SourceGeneric),
			Kind:       string(model.KindAlert),
			Status:     string(model.StatusSucceeded), // resolved
			Env:        "prod",
			Service:    "worker",
			Title:      "QueueBacklog resolved on worker (prod)",
			URL:        "https://alerts.acme.dev/QueueBacklog",
			DurationMS: &ms,
		}))
	}

	// An alert firing soon after api's last prod deploy, for `wtc around` and
	// `wtc blast` to correlate.
	if exampleSHA != "" {
		firing := lastProd["api"].Add(12 * time.Minute)
		if firing.After(now) {
			firing = now
		}
		reqs = append(reqs, request(run, "alert", "prod", firing, generic.Request{
			Source:  string(model.SourceGeneric),
			Kind:    string(model.KindAlert),
			Status:  string(model.StatusStarted),
			Env:     "prod",
			Service: "api",
			Title:   "HighErrorRate firing on api (prod)",
			URL:     "https://alerts.acme.dev/HighErrorRate",
		}))
	} else {
		// days==1: no release reached prod. Point the hint at the newest build.
		exampleSHA = fakeSHA(run, "api", days-1)
	}

	return reqs, exampleSHA
}

// deploy builds a succeeded deploy request for a service into an env.
func deploy(run, svc, env, sha, short, artifact string, ts time.Time, actor string) generic.Request {
	return request(run, "deploy-"+env, svc, ts, generic.Request{
		Source:   string(model.SourceHelm),
		Kind:     string(model.KindDeploy),
		Status:   string(model.StatusSucceeded),
		Env:      env,
		Cluster:  clusterOf(env),
		Service:  svc,
		Repo:     repoOf(svc),
		Actor:    actor,
		Ref:      sha,
		Artifact: artifact,
		Title:    fmt.Sprintf("deploy %s to %s (sha-%s)", svc, env, short),
	})
}

// merge builds the merged pull request a release came from.
func merge(run, svc, sha, title string, number int, ts time.Time, author string) generic.Request {
	files := []string{"src/" + svc + "/main.go"}
	if m := migrations[title]; m != "" {
		files = append(files, m)
	}
	return request(run, "merge", svc, ts, generic.Request{
		Source:  string(model.SourceGeneric),
		Kind:    string(model.KindMerge),
		Status:  string(model.StatusSucceeded),
		Service: svc,
		Repo:    repoOf(svc),
		Actor:   author,
		Ref:     sha,
		Files:   files,
		Title:   fmt.Sprintf("PR #%d merged: %s", number, title),
		URL:     fmt.Sprintf("https://github.com/%s/pull/%d", repoOf(svc), number),
	})
}

// promotion builds the merged pull request that brings a version to env.
func promotion(run, svc, env, sha string, number int, ts time.Time, author string) generic.Request {
	tag := "sha-" + sha[:7]
	r := merge(run, svc, fakeSHA(run, svc+"-to-"+env, number), fmt.Sprintf("promote %s to %s in %s", svc, tag, env), number, ts, author)
	r.Env = env
	r.DedupKey = fmt.Sprintf("demo:%s:promote-%s:%s:%d", run, env, svc, number)
	r.Details = map[string]any{"image_bumps": []map[string]string{
		{"file": "infrastructure/overlays/" + env + "/kustomization.yaml", "new": tag},
	}}
	return r
}

// repoOf maps a demo service to the source repo that produces it. Most demo
// services are single-service repos (acme/<svc>); the storefront apps ship from
// ONE monorepo, so repo != service for them — the case the `repo` facet exists
// to disambiguate.
func repoOf(svc string) string {
	switch svc {
	case "catalog", "checkout":
		return "acme/storefront"
	default:
		return "acme/" + svc
	}
}

// monorepoEvents highlights the monorepo case the `repo` facet is built for:
// two apps (catalog, checkout) shipped from one repo (acme/storefront), plus two
// merged PRs. The cross-app PR carries a repo but NO single service — it touched
// both apps and shared code — exactly the row that reads as "serviceless" until
// you facet by repo. The single-app PR resolves to checkout.
func monorepoEvents(now time.Time, run string) []generic.Request {
	const repo = "acme/storefront"
	var reqs []generic.Request

	// A recent release of each app: build → dev/staging/prod.
	for ai, app := range []string{"catalog", "checkout"} {
		sha := fakeSHA(run, app, 900)
		short := sha[:7]
		artifact := fmt.Sprintf("ghcr.io/acme/storefront/%s:sha-%s", app, short)
		bt := now.Add(-30 * time.Hour).Add(-time.Duration(ai) * 53 * time.Minute)
		reqs = append(reqs, request(run, "build", app, bt, generic.Request{
			Source:   string(model.SourceGeneric),
			Kind:     string(model.KindBuild),
			Status:   string(model.StatusSucceeded),
			Service:  app,
			Repo:     repo,
			Actor:    "ci-bot",
			Ref:      sha,
			Artifact: artifact,
			Title:    commit(app, 0),
		}))
		reqs = append(reqs,
			deploy(run, app, "dev", sha, short, artifact, bt.Add(8*time.Minute), "flux-bot"),
			deploy(run, app, "staging", sha, short, artifact, bt.Add(5*time.Hour), "alice"),
			deploy(run, app, "prod", sha, short, artifact, bt.Add(24*time.Hour), "bob"),
		)
	}

	// Two merged PRs on the monorepo. #48 touched both apps + shared design
	// tokens → no single service (repo carries it); #45 is scoped to one app.
	reqs = append(reqs,
		request(run, "pr-48", "storefront", now.Add(-31*time.Hour), generic.Request{
			Source: string(model.SourceGeneric),
			Kind:   string(model.KindMerge),
			Status: string(model.StatusSucceeded),
			Repo:   repo,
			Actor:  "carol",
			Ref:    fakeSHA(run, "sf-48", 48),
			Files:  []string{"ui/button.tsx"},
			Title:  "PR #48 merged: feat(ui): restyle shared button component",
			URL:    "https://github.com/acme/storefront/pull/48",
		}),
		request(run, "pr-45", "checkout", now.Add(-40*time.Hour), generic.Request{
			Source:  string(model.SourceGeneric),
			Kind:    string(model.KindMerge),
			Status:  string(model.StatusSucceeded),
			Repo:    repo,
			Service: "checkout",
			Actor:   "alice",
			Ref:     fakeSHA(run, "sf-45", 45),
			Files:   []string{"checkout/express.tsx"},
			Title:   "PR #45 merged: feat(checkout): add express checkout",
			URL:     "https://github.com/acme/storefront/pull/45",
		}),
	)
	return reqs
}

// request stamps the timestamp and a stable, run-namespaced dedup key onto a
// partially-filled request. tag is a short discriminator (e.g. "deploy-prod").
func request(run, tag, svc string, ts time.Time, r generic.Request) generic.Request {
	r.TS = model.FormatTS(ts)
	r.DedupKey = fmt.Sprintf("demo:%s:%s:%s:%d", run, tag, svc, ts.UnixNano())
	return r
}

// clusterOf maps env → cluster (cluster-per-env; previews land on dev).
func clusterOf(env string) string {
	switch env {
	case "dev", "staging", "prod":
		return env
	default:
		return "dev"
	}
}

func statusIf(failed bool) string {
	if failed {
		return string(model.StatusFailed)
	}
	return string(model.StatusSucceeded)
}

// fakeSHA derives a deterministic 40-hex pseudo-sha from the run nonce and a
// per-release seed, so a release's build and deploys share one ref (the join
// `wtc where` walks) without pulling in a crypto dependency.
func fakeSHA(run, svc string, n int) string {
	var b []byte
	for i := 0; len(b) < 20; i++ {
		h := fnv.New64a()
		_, _ = fmt.Fprintf(h, "%s|%s|%d|%d", run, svc, n, i)
		b = h.Sum(b)
	}
	return fmt.Sprintf("%x", b[:20])
}
