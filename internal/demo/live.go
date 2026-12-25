package demo

import (
	"fmt"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
)

// liveChanges are what ships while the live demo is open. They leave api and
// worker alone, so the alert and the stuck deploy in the seeded story stay put.
var liveChanges = []struct{ service, title string }{
	{"web", "feat: suggest searches as you type"},
	{"checkout", "fix: show delivery cost before payment"},
	{"catalog", "feat: filter products by size"},
	{"web", "fix: stop the basket count flickering"},
	{"checkout", "feat: save more than one address"},
	{"catalog", "perf: load product pages from cache"},
	{"web", "feat: add a recently viewed list"},
	{"checkout", "fix: explain why a card was declined"},
	{"catalog", "fix: hide products that are sold out"},
}

// liveStages are the stops of one change once it is merged: its build, then each
// environment. A stop takes two steps, started and succeeded.
var liveStages = []string{"build", "dev", "staging", "prod"}

// LiveSteps is how many steps take one change to prod.
const LiveSteps = 9

// Live is the step-th thing to happen after the seeded history: one change at a
// time goes from its merge to prod.
func Live(now time.Time, run string, step int) generic.Request {
	n := step / LiveSteps
	change := liveChanges[n%len(liveChanges)]
	title := change.title
	if round := n / len(liveChanges); round > 0 {
		title = fmt.Sprintf("%s (part %d)", title, round+1)
	}
	sha := fakeSHA(run, "live", n)
	artifact := fmt.Sprintf("ghcr.io/%s:sha-%s", repoOf(change.service), sha[:7])
	if repo := repoOf(change.service); repo == "acme/storefront" {
		artifact = fmt.Sprintf("ghcr.io/%s/%s:sha-%s", repo, change.service, sha[:7])
	}

	step %= LiveSteps
	if step == 0 {
		r := merge(run, change.service, sha, title, 301+n, now, actors[(n+1)%len(actors)])
		r.DedupKey = fmt.Sprintf("demo:%s:live:%d:merge", run, n)
		return r
	}
	step--
	stage := liveStages[step/2]
	var r generic.Request
	if stage == "build" {
		r = request(run, stage, change.service, now, generic.Request{
			Source:   string(model.SourceGeneric),
			Kind:     string(model.KindBuild),
			Service:  change.service,
			Repo:     repoOf(change.service),
			Actor:    "ci-bot",
			Ref:      sha,
			Artifact: artifact,
			Title:    title,
		})
	} else {
		actor := "flux-bot"
		if stage != "dev" {
			actor = actors[n%len(actors)]
		}
		r = deploy(run, change.service, stage, sha, sha[:7], artifact, now, actor)
	}
	r.Status = string(model.StatusStarted)
	if step%2 == 1 {
		r.Status = string(model.StatusSucceeded)
	}
	// Both steps of a stop are the same row, so the key can't hold the time.
	r.DedupKey = fmt.Sprintf("demo:%s:live:%d:%s", run, n, stage)
	return r
}

// Owner is the made-up service catalog: the team behind each service.
func Owner(service, repo string) string {
	switch {
	case service == "api":
		return "core"
	case service == "worker":
		return "fulfilment"
	case service == "web", repo == "acme/storefront":
		return "storefront"
	}
	return ""
}
