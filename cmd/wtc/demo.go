package main

import (
	"fmt"
	"hash/fnv"
	"time"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
)

// newDemoCmd seeds a synthetic week of change events so log/where/diff and the
// UI can be tried without wiring any real source. Events post through the API
// (the CLI never opens the DB) via /ingest/generic, so the daemon must be up.
func newDemoCmd(flags *clientFlags) *cobra.Command {
	var days int

	cmd := &cobra.Command{
		Use:   "demo",
		Short: "Seed a synthetic week of change events (posts to /ingest/generic)",
		Long: `Seed a self-contained synthetic history — builds, deploys promoted
dev → staging → prod with realistic lag, a few build failures, ephemeral
pr-* envs, a manual change and an alert — so you can explore log, where,
diff, around and the UI without wiring GitHub or Flux.

Each run posts a fresh now-anchored window (unique dedup keys), so calling
it repeatedly stacks more history rather than updating in place.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if days < 1 {
				return fmt.Errorf("--days must be >= 1")
			}
			c := flags.resolve()
			reqs, exampleSHA := buildDemoEvents(time.Now().UTC(), days, model.NewID())

			var deduped int
			for _, r := range reqs {
				resp, err := c.IngestGeneric(cmd.Context(), r)
				if err != nil {
					return fmt.Errorf("seed %q: %w", r.DedupKey, err)
				}
				if resp.Deduped {
					deduped++
				}
			}

			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "seeded %d events over %d days", len(reqs), days)
			if deduped > 0 {
				_, _ = fmt.Fprintf(out, " (%d updated existing)", deduped)
			}
			_, _ = fmt.Fprintf(out, "\n\nTry:\n")
			_, _ = fmt.Fprintf(out, "  wtc log --since %dh\n", days*24)
			_, _ = fmt.Fprintf(out, "  wtc diff staging prod\n")
			_, _ = fmt.Fprintf(out, "  wtc where %s\n", exampleSHA[:7])
			return nil
		},
	}
	cmd.Flags().IntVar(&days, "days", 7, "span of synthetic history in days")
	return cmd
}

// demoServices are the fictional microservices the seed data revolves around.
var demoServices = []string{"api", "web", "worker"}

// demoActors rotate as the humans opening staging/prod promotion PRs.
var demoActors = []string{"alice", "bob", "carol"}

// demoCommits are the changes each service ships, oldest first. A longer history
// goes round again, numbered, so titles stay unique.
var demoCommits = map[string][]string{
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

func demoCommit(svc string, n int) string {
	list := demoCommits[svc]
	if n < len(list) {
		return list[n]
	}
	return fmt.Sprintf("%s (part %d)", list[n%len(list)], n/len(list)+1)
}

// demoLag spreads a delay over [lo, hi), the same way every time.
func demoLag(svc string, n int, lo, hi time.Duration) time.Duration {
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%s|%d", svc, n)
	return lo + time.Duration(h.Sum32()%1000)*(hi-lo)/1000
}

// buildDemoEvents returns a deterministic (given now/days/run) set of generic
// ingest requests spanning the last `days`, plus one example sha that reached
// prod (handy for a `wtc where` hint). run namespaces the dedup keys so repeat
// invocations accumulate instead of colliding.
//
// Sources are limited to those /ingest/generic accepts (generic, helm, manual);
// github/flux/alertmanager are reserved for their own ingest paths.
func buildDemoEvents(now time.Time, days int, run string) ([]generic.Request, string) {
	var reqs []generic.Request
	var exampleSHA string

	// emit appends a deploy only if it is already in the past — the newest
	// release's later stages (prod) fall in the future and are naturally
	// skipped, giving `wtc diff staging prod` real drift to show.
	emit := func(svc, env, sha, short, artifact string, ts time.Time, actor string, status model.Status) bool {
		if ts.After(now) {
			return false
		}
		d := demoDeploy(run, svc, env, sha, short, artifact, ts, actor)
		d.Status = string(status)
		reqs = append(reqs, d)
		return true
	}
	lastProd := map[string]time.Time{} // newest prod deploy per service

	for si, svc := range demoServices {
		for r := 0; r < days; r++ {
			ageDays := days - 1 - r // r == days-1 → newest release
			// Build ~6h before its release slot so the newest release's build
			// and early deploys are already in the past; stagger services so a
			// day's releases don't share a timestamp.
			bt := now.
				Add(-time.Duration(ageDays) * 24 * time.Hour).
				Add(-6 * time.Hour).
				Add(-time.Duration(si) * 97 * time.Minute)
			sha := demoSHA(run, svc, r)
			short := sha[:7]
			artifact := fmt.Sprintf("ghcr.io/acme/%s:sha-%s", svc, short)

			// Every 7th build fails — but never the newest release, so the
			// tip of each service always has a clean pipeline to inspect.
			failed := (si+r)%7 == 6 && ageDays != 0

			reqs = append(reqs, demoReq(run, "build", svc, bt, generic.Request{
				Source:   string(model.SourceGeneric),
				Kind:     string(model.KindBuild),
				Status:   statusIf(failed),
				Service:  svc,
				Repo:     demoRepo(svc),
				Actor:    "ci-bot",
				Ref:      sha,
				Artifact: artifact,
				Title:    demoCommit(svc, r),
				URL:      fmt.Sprintf("https://ci.acme.dev/%s/runs/%d", svc, r+1),
			}))
			if failed {
				continue // failed build never promotes
			}

			// dev auto-reconciles minutes after the build; staging a few hours
			// later (human merge); prod lags most of a day.
			emit(svc, "dev", sha, short, artifact, bt.Add(8*time.Minute), "flux-bot", model.StatusSucceeded)
			staged := bt.Add(demoLag(svc, r, 90*time.Minute, 4*time.Hour))
			by := demoActors[(r+si)%len(demoActors)]
			if svc == "web" && ageDays == 3 {
				// A rollout that failed, then went through on the second try.
				emit(svc, "staging", sha, short, artifact, staged.Add(-40*time.Minute), by, model.StatusFailed)
			}
			emit(svc, "staging", sha, short, artifact, staged, by, model.StatusSucceeded)
			prod := staged.Add(demoLag(svc, r+days, 7*time.Hour, 18*time.Hour))
			by = demoActors[(r+si+1)%len(demoActors)]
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

	// Two ephemeral PR environments in the last couple of days.
	reqs = append(reqs,
		demoDeploy(run, "api", "pr-501", demoSHA(run, "api-pr", 501), demoSHA(run, "api-pr", 501)[:7],
			"ghcr.io/acme/api:pr-501", now.Add(-30*time.Hour), "alice"),
		demoDeploy(run, "web", "pr-502", demoSHA(run, "web-pr", 502), demoSHA(run, "web-pr", 502)[:7],
			"ghcr.io/acme/web:pr-502", now.Add(-6*time.Hour), "bob"),
	)

	// The monorepo case the `repo` facet exists for.
	reqs = append(reqs, demoMonorepoEvents(now, run)...)

	// A hand-recorded change and a config bump — not everything flows through CI.
	reqs = append(reqs,
		demoReq(run, "manual", "prod", now.Add(-46*time.Hour), generic.Request{
			Source: string(model.SourceManual),
			Kind:   string(model.KindManual),
			Status: string(model.StatusSucceeded),
			Env:    "prod",
			Actor:  "carol",
			Title:  "rotated production database credentials",
		}),
		demoReq(run, "config", "prod", now.Add(-70*time.Hour), generic.Request{
			Source:  string(model.SourceGeneric),
			Kind:    string(model.KindConfigChange),
			Status:  string(model.StatusSucceeded),
			Env:     "prod",
			Service: "api",
			Actor:   "alice",
			Title:   "raise api memory limit 512Mi → 768Mi",
		}),
	)

	// An alert that came and went after a worker deploy.
	lasted := 42 * time.Minute
	resolved := lastProd["worker"].Add(15*time.Minute + lasted)
	if _, ok := lastProd["worker"]; ok && resolved.Before(now) {
		ms := lasted.Milliseconds()
		reqs = append(reqs, demoReq(run, "alert", "worker", resolved, generic.Request{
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
		reqs = append(reqs, demoReq(run, "alert", "prod", firing, generic.Request{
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
		exampleSHA = demoSHA(run, "api", days-1)
	}

	return reqs, exampleSHA
}

// demoDeploy builds a succeeded deploy request for a service into an env.
func demoDeploy(run, svc, env, sha, short, artifact string, ts time.Time, actor string) generic.Request {
	return demoReq(run, "deploy-"+env, svc, ts, generic.Request{
		Source:   string(model.SourceHelm),
		Kind:     string(model.KindDeploy),
		Status:   string(model.StatusSucceeded),
		Env:      env,
		Cluster:  demoCluster(env),
		Service:  svc,
		Repo:     demoRepo(svc),
		Actor:    actor,
		Ref:      sha,
		Artifact: artifact,
		Title:    fmt.Sprintf("deploy %s to %s (sha-%s)", svc, env, short),
	})
}

// demoRepo maps a demo service to the source repo that produces it. Most demo
// services are single-service repos (acme/<svc>); the storefront apps ship from
// ONE monorepo, so repo != service for them — the case the `repo` facet exists
// to disambiguate.
func demoRepo(svc string) string {
	switch svc {
	case "catalog", "checkout":
		return "acme/storefront"
	default:
		return "acme/" + svc
	}
}

// demoMonorepoEvents highlights the monorepo case the `repo` facet is built for:
// two apps (catalog, checkout) shipped from one repo (acme/storefront), plus two
// merged PRs. The cross-app PR carries a repo but NO single service — it touched
// both apps and shared code — exactly the row that reads as "serviceless" until
// you facet by repo. The single-app PR resolves to checkout.
func demoMonorepoEvents(now time.Time, run string) []generic.Request {
	const repo = "acme/storefront"
	var reqs []generic.Request

	// A recent release of each app: build → dev/staging/prod.
	for ai, app := range []string{"catalog", "checkout"} {
		sha := demoSHA(run, app, 900)
		short := sha[:7]
		artifact := fmt.Sprintf("ghcr.io/acme/storefront/%s:sha-%s", app, short)
		bt := now.Add(-30 * time.Hour).Add(-time.Duration(ai) * 53 * time.Minute)
		reqs = append(reqs, demoReq(run, "build", app, bt, generic.Request{
			Source:   string(model.SourceGeneric),
			Kind:     string(model.KindBuild),
			Status:   string(model.StatusSucceeded),
			Service:  app,
			Repo:     repo,
			Actor:    "ci-bot",
			Ref:      sha,
			Artifact: artifact,
			Title:    demoCommit(app, 0),
		}))
		reqs = append(reqs,
			demoDeploy(run, app, "dev", sha, short, artifact, bt.Add(8*time.Minute), "flux-bot"),
			demoDeploy(run, app, "staging", sha, short, artifact, bt.Add(5*time.Hour), "alice"),
			demoDeploy(run, app, "prod", sha, short, artifact, bt.Add(24*time.Hour), "bob"),
		)
	}

	// Two merged PRs on the monorepo. #48 touched both apps + shared design
	// tokens → no single service (repo carries it); #45 is scoped to one app.
	reqs = append(reqs,
		demoReq(run, "pr-48", "storefront", now.Add(-31*time.Hour), generic.Request{
			Source: string(model.SourceGeneric),
			Kind:   string(model.KindMerge),
			Status: string(model.StatusSucceeded),
			Repo:   repo,
			Actor:  "carol",
			Ref:    demoSHA(run, "sf-48", 48),
			Title:  "PR #48 merged: feat(ui): restyle shared button component",
			URL:    "https://github.com/acme/storefront/pull/48",
		}),
		demoReq(run, "pr-45", "checkout", now.Add(-40*time.Hour), generic.Request{
			Source:  string(model.SourceGeneric),
			Kind:    string(model.KindMerge),
			Status:  string(model.StatusSucceeded),
			Repo:    repo,
			Service: "checkout",
			Actor:   "alice",
			Ref:     demoSHA(run, "sf-45", 45),
			Title:   "PR #45 merged: feat(checkout): add express checkout",
			URL:     "https://github.com/acme/storefront/pull/45",
		}),
	)
	return reqs
}

// demoReq stamps the timestamp and a stable, run-namespaced dedup key onto a
// partially-filled request. tag is a short discriminator (e.g. "deploy-prod").
func demoReq(run, tag, svc string, ts time.Time, r generic.Request) generic.Request {
	r.TS = model.FormatTS(ts)
	r.DedupKey = fmt.Sprintf("demo:%s:%s:%s:%d", run, tag, svc, ts.UnixNano())
	return r
}

// demoCluster maps env → cluster (cluster-per-env; ephemeral pr-* land on dev).
func demoCluster(env string) string {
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

// demoSHA derives a deterministic 40-hex pseudo-sha from the run nonce and a
// per-release seed, so a release's build and deploys share one ref (the join
// `wtc where` walks) without pulling in a crypto dependency.
func demoSHA(run, svc string, n int) string {
	var b []byte
	for i := 0; len(b) < 20; i++ {
		h := fnv.New64a()
		_, _ = fmt.Fprintf(h, "%s|%s|%d|%d", run, svc, n, i)
		b = h.Sum(b)
	}
	return fmt.Sprintf("%x", b[:20])
}
