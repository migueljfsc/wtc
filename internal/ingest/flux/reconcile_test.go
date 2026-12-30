package flux

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestChanges(t *testing.T) {
	for fixture, want := range map[string][]string{
		"kustomization_changed_deployment.json":       {"Deployment/infra-hera/cert configured"},
		"kustomization_pruned_objects.json":           {"Service/infra-hera/cert deleted", "ClusterRole/cert-reader deleted"},
		"kustomization_oci_progressing.json":          {"HelmRelease/default/api configured"},
		"kustomization_health_passed.json":            nil,
		"kustomization_nothing_changed.json":          nil,
		"kustomization_build_failed.json":             nil,
		"kustomization_changed_release_partly.json":   nil,
		"kustomization_finalized.json":                nil, // a removal, not a deploy that deletes
		"helmrelease_upgrade_same_chart.json":         nil,
		"kustomization_changed_deployment_fixed.json": {"Deployment/infra-hera/cert configured"},
	} {
		_, _, report := Normalize(loadEvent(t, fixture), testNow)
		var got []string
		for _, c := range report.Changes {
			got = append(got, c.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", fixture, got, want)
		}
	}
}

// What Flux is applying is a deploy that has started.
func TestGoldenKustomizationChanges(t *testing.T) {
	ev, facts, report := Normalize(loadEvent(t, "kustomization_changed_deployment.json"), testNow)
	if err := ev.Validate(); err != nil {
		t.Fatal(err)
	}
	if ev.Kind != model.KindDeploy || ev.Status != model.StatusStarted || ev.Ref != "a821a5bc3c3bab1cafe6cf57f29d7fda561f81e4" || ev.Artifact != "" {
		t.Errorf("%s %s %q %q", ev.Kind, ev.Status, ev.Ref, ev.Artifact)
	}
	if ev.Title != "Kustomization hera/infra-cert: Deployment cert configured" || !strings.Contains(ev.Payload, `"changes":["Deployment/infra-hera/cert configured"]`) {
		t.Errorf("%q %s", ev.Title, ev.Payload)
	}
	if !strings.HasPrefix(ev.DedupKey, report.Same) || !strings.HasPrefix(report.Same, report.Object) || facts.ObjectName != "infra-cert" {
		t.Errorf("key %q, %+v, %+v", ev.DedupKey, report, facts)
	}
	if ev, _, _ := Normalize(loadEvent(t, "kustomization_health_passed.json"), testNow); ev != nil {
		t.Errorf("nothing was applied by then: %+v", ev)
	}
}

func TestTitleOfChanges(t *testing.T) {
	fe := loadEvent(t, "kustomization_changed_deployment.json")
	for message, want := range map[string]string{
		"Service/shop/api created\nDeployment/shop/api configured":                                         "Service api created, Deployment api configured",
		"Service/shop/api created\nDeployment/shop/api configured\nClusterRole/system:x deleted":           "Service api created and 2 more",
		"Service/shop/api created\nService/shop/web created\nService/shop/worker created\nJob/a/b created": "Service api created and 3 more",
	} {
		fe.Message = message
		if ev, _, _ := Normalize(fe, testNow); ev.Title != "Kustomization hera/infra-cert: "+want {
			t.Errorf("%q, want %q", ev.Title, want)
		}
	}
}

func TestCarried(t *testing.T) {
	for message, want := range map[string]string{
		"HelmRelease/shop/api configured": "HelmRelease/shop/api",
		"HelmRelease/shop/api created\nHelmRepository/shop/charts created\nConfigMap/shop/values created": "HelmRelease/shop/api",
		"GitRepository/flux-system/api created\nKustomization/shop/api created":                           "Kustomization/shop/api",
		"HelmRelease/shop/api deleted":                                                                              "HelmRelease/shop/api",
		"HelmRelease/shop/api configured\nDeployment/shop/web configured":                                           "",
		"ConfigMap/shop/settings configured":                                                                        "", // nobody else reports that
		"HelmRepository/shop/charts configured":                                                                     "",
		"Kustomize/shop/api created\nHelmRelease/shop/api created":                                                  "",
		"HelmRelease/shop/api configured\nImageUpdateAutomation/shop/images configured\nAlert/shop/chat configured": "HelmRelease/shop/api",
		"HelmRelease/shop/api configured\nProvider/provider-aws-s3 configured":                                      "", // of Crossplane, which installs it
	} {
		var got []string
		for _, c := range Carried(changesIn(message)) {
			got = append(got, c.Kind+"/"+c.Namespace+"/"+c.Name)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: %q, want %q", message, got, want)
		}
	}
}

func TestOnlySetup(t *testing.T) {
	for fixture, want := range map[string]bool{
		"kustomization_changed_automation.json": true,
		"kustomization_changed_crossplane.json": false,
		"kustomization_changed_release.json":    false,
	} {
		_, _, report := Normalize(loadEvent(t, fixture), testNow)
		if got := OnlySetup(report.Changes); got != want || len(report.Changes) == 0 {
			t.Errorf("%s: %t, want %t for %v", fixture, got, want, report.Changes)
		}
	}
	for message, want := range map[string]bool{
		"Bucket/flux-system/charts configured":                                   true, // one to fetch from
		"Bucket/shop-invoices configured":                                        false,
		"ImagePolicy/flux-system/api configured\nDeployment/shop/api configured": false,
	} {
		if got := OnlySetup(changesIn(message)); got != want {
			t.Errorf("%q: %t, want %t", message, got, want)
		}
	}
}

// Kubernetes gives up on a rollout after 10 minutes, and Flux has other words for it then.
func TestStillUnhealthy(t *testing.T) {
	fails := func(message string) *model.Event {
		return &model.Event{Status: model.StatusFailed, Payload: mustPayload(map[string]any{"message": message})}
	}
	first := fails("health check failed after 30.015928763s: timeout waiting for: [Deployment/shop/api status: 'InProgress']")
	for message, want := range map[string]bool{
		"health check failed after 10.034041ms: failed early due to stalled resources: [Deployment/shop/api status: 'Failed']": true,
		"health check failed after 30.007779639s: timeout waiting for: [Deployment/shop/api status: 'InProgress']":             true,
		"health check failed after 1m0.5s: timeout waiting for: [Deployment/shop/web status: 'InProgress']":                    false,
		"kustomize build failed: accumulating resources":                                                                       false,
	} {
		if got := sameFailure(fails(message), first); got != want {
			t.Errorf("%q: %t, want %t", message, got, want)
		}
	}
}

func TestSettle(t *testing.T) {
	load := func(fixture string) (*model.Event, Report) {
		ev, _, report := Normalize(loadEvent(t, fixture), testNow)
		return ev, report
	}
	const (
		changed, failed = "kustomization_changed_deployment.json", "kustomization_health_failed.json"
		fixing, fixed   = "kustomization_changed_deployment_fixed.json", "kustomization_changed_deployment_succeeded.json"
	)

	// Finished, one way or the other.
	started, _ := load(changed)
	ev, report := load(failed)
	if !report.Settle(ev, started) || ev.DedupKey != started.DedupKey || ev.Kind != model.KindDeploy || ev.Status != model.StatusFailed ||
		ev.Title != "Kustomization hera/infra-cert: HealthCheckFailed" || !strings.Contains(ev.Payload, `"changes":["Deployment/infra-hera/cert configured"]`) || !strings.Contains(ev.Payload, "timeout waiting for") {
		t.Errorf("%+v", ev)
	}
	if ev.DurationMS == nil || *ev.DurationMS != 30_000 {
		t.Errorf("took %v ms", ev.DurationMS)
	}
	broken := ev
	started, _ = load(fixing)
	ev, report = load(fixed)
	if !report.Settle(ev, started) || ev.DedupKey != started.DedupKey || ev.Status != model.StatusSucceeded || ev.Title != started.Title {
		t.Errorf("%+v", ev)
	}
	if ev.DurationMS == nil || *ev.DurationMS != 5_221 { // as Flux says
		t.Errorf("took %v ms", ev.DurationMS)
	}
	works := ev

	// Its outcome never arrived, but that of the next commit did.
	started, _ = load(changed)
	ev, report = load(fixed)
	if !report.Settle(ev, started) || ev.DedupKey != started.DedupKey || ev.Status != model.StatusSucceeded || ev.Title != started.Title ||
		ev.Ref != started.Ref || ev.DurationMS != nil || !strings.Contains(ev.Payload, "a821a5bc") || strings.Contains(ev.Payload, "f6f68216") {
		t.Errorf("%+v", ev)
	}

	// Reported again.
	if ev, report := load(failed); report.Settle(ev, broken) {
		t.Errorf("failing again: %+v", ev)
	}
	if ev, report := load(fixed); report.Settle(ev, works) {
		t.Errorf("fine again: %+v", ev)
	}
	// Later commits can't do better until somebody repairs it.
	fe := loadEvent(t, failed)
	fe.Metadata["revision"], fe.Message = "latest@sha256:0123", strings.ReplaceAll(fe.Message, "30.011346013s", "30.008177389s")
	still, _, report := Normalize(fe, testNow)
	if !report.Settle(still, broken) || still.Kind != model.KindReconcile || still.Status != model.StatusFailed || still.DedupKey == broken.DedupKey {
		t.Errorf("another commit that fails the same way: %+v", still)
	}
	if ev, report := load(fixed); !report.Settle(ev, still) || ev.Kind != model.KindDeploy || ev.Title != "Kustomization hera/infra-cert: recovered" {
		t.Errorf("repaired after that: %+v", ev)
	}
	fe.Message = "health check failed after 30s: timeout waiting for: [Job/infra-hera/migrate status: 'InProgress']"
	if ev, _, report := Normalize(fe, testNow); !report.Settle(ev, broken) {
		t.Error("another failure")
	}
	// It recovered by itself.
	if ev, report := load(fixed); true {
		again := *works
		again.Status = model.StatusFailed
		if !report.Settle(ev, &again) || ev.Kind != model.KindDeploy || ev.DedupKey == again.DedupKey {
			t.Errorf("%+v", ev)
		}
	}
	// Applied after a commit that was broken, without a word on what changed.
	if ev, report := load(fixed); !report.Settle(ev, broken) || ev.Kind != model.KindDeploy {
		t.Errorf("%+v", ev)
	}

	// Another commit, which changed nothing here.
	ev, report = load("kustomization_nothing_changed.json")
	before := *ev
	before.DedupKey = report.Object + "main@sha1:0000000:ReconciliationSucceeded:2026-12-26T15:00:00Z"
	if !report.Settle(ev, &before) || ev.Kind != model.KindReconcile || ev.Status != model.StatusSucceeded || ev.Title != "Kustomization shop-prod/booking: nothing changed" {
		t.Errorf("%+v", ev)
	}
	if err := ev.Validate(); err != nil {
		t.Error(err)
	}
	// The first that wtc hears of it.
	if ev, report := load("kustomization_nothing_changed.json"); !report.Settle(ev, nil) || ev.Kind != model.KindDeploy || ev.Title != "Kustomization shop-prod/booking: already running" {
		t.Errorf("%+v", ev)
	}

	// Deleted. A last success follows, unless it is a new one with the same name.
	gone, report := load("kustomization_finalized.json")
	if !report.Settle(gone, works) || gone.Kind != model.KindRemoval {
		t.Errorf("%+v", gone)
	}
	if ev, report := load("kustomization_finalized_echo.json"); report.Settle(ev, gone) {
		t.Errorf("%+v", ev)
	}
	fe = loadEvent(t, "kustomization_finalized_echo.json")
	fe.InvolvedObject.UID = "another"
	if ev, _, report := Normalize(fe, testNow); !report.Settle(ev, gone) || ev.Kind != model.KindDeploy {
		t.Errorf("%+v", ev)
	}
}

func TestAmend(t *testing.T) {
	reconciled, _, report := Normalize(loadEvent(t, "kustomization_changed_deployment_succeeded.json"), testNow)
	before := *reconciled
	before.DedupKey = report.Object + "x"
	report.Settle(reconciled, &before)
	if reconciled.Kind != model.KindReconcile {
		t.Fatal(reconciled.Kind)
	}

	// What it changed arrives after its outcome, and then once more.
	_, _, late := Normalize(loadEvent(t, "kustomization_changed_deployment_fixed.json"), testNow)
	if !late.Amend(reconciled) || reconciled.Title != "Kustomization hera/infra-cert: Deployment cert configured" || reconciled.Status != model.StatusSucceeded ||
		!strings.Contains(reconciled.Payload, `"changes":["Deployment/infra-hera/cert configured"]`) || !strings.Contains(reconciled.Payload, "Reconciliation finished") {
		t.Errorf("%+v", reconciled)
	}
	if late.Amend(reconciled) {
		t.Error("the same changes twice")
	}

	// Objects are pruned after the others are applied.
	_, _, pruned := Normalize(loadEvent(t, "kustomization_pruned_objects.json"), testNow)
	if !pruned.Amend(reconciled) || reconciled.Title != "Kustomization hera/infra-cert: Deployment cert configured and 2 more" || len(ChangesOf(*reconciled)) != 3 {
		t.Errorf("%+v", reconciled)
	}
}

// Something else changed the objects back and forth: that is news once.
func TestSameCommitAgain(t *testing.T) {
	ev, _, report := Normalize(loadEvent(t, "kustomization_changed_deployment_fixed.json"), testNow)
	ev.Status = model.StatusSucceeded
	next := func(last *model.Event) (*model.Event, bool) {
		fe := loadEvent(t, "kustomization_changed_deployment_fixed.json")
		fe.Timestamp = fe.Timestamp.Add(time.Hour)
		again, _, report := Normalize(fe, testNow)
		return again, report.Settle(again, last)
	}
	corrected, ok := next(ev)
	if !ok || corrected.DedupKey == ev.DedupKey || corrected.Kind != model.KindDeploy || corrected.Status != model.StatusStarted || !strings.Contains(corrected.Payload, `"same_commit":true`) {
		t.Errorf("%v %+v", ok, corrected)
	}
	corrected.Status = model.StatusSucceeded
	if again, ok := next(corrected); ok {
		t.Errorf("%+v", again)
	}
	_ = report
}

// Helm's drift detection finds what somebody changed outside of git.
func TestDrift(t *testing.T) {
	const prefix = "HelmRelease shop-dev/booking: "
	for fixture, want := range map[string]string{
		"helmrelease_drift_detected.json":  "Deployment booking changed outside of git",
		"helmrelease_drift_corrected.json": "Deployment booking changed outside of git, undone",
		"helmrelease_drift_removed.json":   "Deployment booking removed outside of git",
		"helmrelease_drift_recreated.json": "Deployment booking removed outside of git, undone",
	} {
		ev, _, _ := Normalize(loadEvent(t, fixture), testNow)
		if err := ev.Validate(); err != nil {
			t.Error(err)
		}
		if ev.Title != prefix+want || ev.Kind != model.KindManual || ev.Status != model.StatusSucceeded || ev.Actor != "" || ev.Artifact != "" {
			t.Errorf("%s: %+v", fixture, ev)
		}
	}

	load := func(fixture string) (*model.Event, Report) {
		ev, _, report := Normalize(loadEvent(t, fixture), testNow)
		return ev, report
	}
	found, report := load("helmrelease_drift_detected.json")
	upgraded, _ := load("helmrelease_upgrade_same_chart.json")
	if !report.Settle(found, upgraded) || !strings.HasPrefix(found.DedupKey, report.Object) {
		t.Errorf("%+v", found)
	}
	if again, report := load("helmrelease_drift_detected.json"); report.Settle(again, found) {
		t.Error("the same once more")
	}
	if other, report := load("helmrelease_drift_removed.json"); !report.Settle(other, found) {
		t.Error("something else")
	}
	undone, report := load("helmrelease_drift_corrected.json")
	if !report.Undoes(found) || report.Undoes(upgraded) || report.Undoes(nil) || report.Undoes(undone) {
		t.Error("what it undoes")
	}
	if late, report := load("helmrelease_drift_detected.json"); report.Undoes(undone) || report.Settle(late, undone) {
		t.Error("found after it was undone")
	}
}

// A new commit in a repo runs nowhere yet. That it can't be read is worth knowing.
// The version that Flux puts back is what the release brought, with both of its commits.
func TestDriftAfterADeployByHand(t *testing.T) {
	undone, _, report := Normalize(loadEvent(t, "helmrelease_drift_corrected.json"), time.Now())
	report.Replaced = &model.Event{Ref: "abc1234", Artifact: "booking@6.14.0", Payload: `{"chart_commit":"abc1234","manifests_commit":"def5678"}`}
	if !report.Settle(undone, nil) || undone.Kind != model.KindDeploy || undone.Ref != "abc1234" || undone.Artifact != "booking@6.14.0" {
		t.Errorf("%+v", undone)
	}
	if chart, manifests := undone.ChartFromGit(); chart != "abc1234" || manifests != "def5678" {
		t.Errorf("made of %q and %q: %s", chart, manifests, undone.Payload)
	}
}

func TestSourceWithoutOutcome(t *testing.T) {
	fe := loadEvent(t, "gitrepository_failed.json")
	fe.Severity = "trace"
	if ev, _, report := Normalize(fe, testNow); report.Settle(ev, nil) {
		t.Errorf("%s is news", ev.Status)
	}
}

// A source deploys nothing. What it fetches isn't anywhere yet, and whoever applies it says so.
func TestSources(t *testing.T) {
	const newer = "2026-12-26T16:52:22Z"
	var last *model.Event
	for i, step := range []struct {
		fixture, at string
		status      model.Status // "" = no news
		attempts    int
	}{
		{"gitrepository_new_artifact.json", "", "", 0},
		{"gitrepository_failed.json", "", model.StatusFailed, 0},
		{"gitrepository_failed.json", "", "", 0},
		{"gitrepository_failed.json", newer, "", 2},
		{"gitrepository_failed.json", newer, "", 2},
		{"gitrepository_recovered.json", "", model.StatusSucceeded, 0},
		{"gitrepository_recovered.json", "", "", 0},
		{"gitrepository_new_artifact.json", newer, "", 0},
		{"gitrepository_failed.json", "", model.StatusFailed, 0},
		{"helmchart_failed.json", "", "", 2},
	} {
		fe := loadEvent(t, step.fixture)
		if step.at != "" {
			fe.Timestamp, _ = time.Parse(time.RFC3339, step.at)
		}
		ev, _, report := Normalize(fe, testNow)
		news := report.Settle(ev, last)
		if news != (step.status != "") || news && ev.Status != step.status {
			t.Errorf("%d %s: %v, %s", i, step.fixture, news, ev.Status)
		}
		if ev.Kind != model.KindReconcile || ev.Ref != "" || ev.Artifact != "" {
			t.Errorf("%s: %s of %q %q", step.fixture, ev.Kind, ev.Ref, ev.Artifact)
		}
		if news {
			last = ev
		} else if report.FailsAgain(ev, last) {
			AddAttempt(last, ev)
		}
		if last == nil {
			continue
		}
		if a := last.Attempts(); a.Times != step.attempts || a.Times > 0 && !a.Last.Equal(fe.Timestamp) {
			t.Errorf("%d %s: tried %+v", i, step.fixture, a)
		}
	}
}
