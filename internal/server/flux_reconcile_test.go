package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// say is one event of Flux about an object, in the shape of the captured ones.
type say struct {
	after   time.Duration
	object  string // Kustomization/shop/api
	sha     string
	reason  string
	message string
}

type fluxStory struct {
	t      *testing.T
	url    string
	st     *store.Store
	start  time.Time
	window time.Duration // of the suppression
}

func newFluxStory(t *testing.T, window time.Duration) *fluxStory {
	ts, st := newFluxTestServer(t, window)
	return &fluxStory{t, ts.URL, st, time.Now().Add(-2 * time.Hour).Truncate(time.Second), window}
}

func (s *fluxStory) post(says ...say) {
	s.t.Helper()
	for _, y := range says {
		p := strings.Split(y.object, "/")
		severity := "info"
		if strings.HasSuffix(y.reason, "Failed") || y.reason == "DriftDetected" {
			severity = "error"
		}
		revision := y.sha
		if p[0] == "Kustomization" && y.sha != "" {
			revision = "main@sha1:" + strings.Repeat(y.sha, 40/len(y.sha))
		}
		body, err := json.Marshal(map[string]any{
			"involvedObject": map[string]any{"kind": p[0], "namespace": p[1], "name": p[2], "uid": y.object},
			"severity":       severity, "timestamp": s.start.Add(y.after).Format(time.RFC3339), "reason": y.reason, "message": y.message,
			"metadata": map[string]any{"cluster": "dev", "revision": revision},
		})
		if err != nil {
			s.t.Fatal(err)
		}
		if resp, rbody := postFlux(s.t, s.url, body, fluxSign(body)); resp.StatusCode >= 300 {
			s.t.Fatalf("%+v: %d %s", y, resp.StatusCode, rbody)
		}
	}
}

// ledger is what a timeline shows, oldest first.
func (s *fluxStory) ledger(kinds ...string) []string {
	s.t.Helper()
	events, _, err := s.st.ListEvents(s.t.Context(), store.Filter{Kinds: kinds})
	if err != nil {
		s.t.Fatal(err)
	}
	out := []string{}
	for _, e := range slices.Backward(events) {
		out = append(out, fmt.Sprintf("%s %s %s", e.Status, e.Ref[:min(1, len(e.Ref))], e.Title))
	}
	return out
}

func (s *fluxStory) want(what string, want ...string) {
	s.t.Helper()
	if got := s.ledger(); !slices.Equal(got, want) {
		s.t.Errorf("%s:\n got %s\nwant %s", what, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

const (
	kust, fine = "Kustomization/shop/api", "ReconciliationSucceeded"
	finished   = "Reconciliation finished in 90ms, next run in 10m0s"
	changedApi = "Deployment/shop/api configured"
)

func TestOnlyChangesAreDeploys(t *testing.T) {
	for _, window := range []time.Duration{0, 10 * time.Minute} {
		s := newFluxStory(t, window)
		s.post(say{0, kust, "a", fine, finished})
		s.want("the first word of it", "succeeded a Kustomization shop/api: already running")

		// Commits to the application's code, and the interval.
		s.post(
			say{time.Minute, kust, "b", fine, finished},
			say{2 * time.Minute, kust, "c", fine, finished},
			say{12 * time.Minute, kust, "c", fine, finished},
		)
		s.want("nothing changed", "succeeded a Kustomization shop/api: already running")
		if got := s.ledger("reconcile"); !slices.Equal(got, []string{"succeeded b Kustomization shop/api: nothing changed", "succeeded c Kustomization shop/api: nothing changed"}) {
			t.Errorf("asked for: %q", got)
		}

		s.post(say{13 * time.Minute, kust, "d", "Progressing", changedApi})
		s.want("on its way", "succeeded a Kustomization shop/api: already running", "started d Kustomization shop/api: Deployment api configured")
		s.post(
			say{14 * time.Minute, kust, "d", "Progressing", "Health check passed in 1m0s"},
			say{14 * time.Minute, kust, "d", fine, "Reconciliation finished in 1m0.5s, next run in 10m0s"},
			say{13 * time.Minute, kust, "d", "Progressing", changedApi}, // sent again
			say{24 * time.Minute, kust, "d", fine, finished},
		)
		s.want("there", "succeeded a Kustomization shop/api: already running", "succeeded d Kustomization shop/api: Deployment api configured")
		events, _, err := s.st.ListEvents(t.Context(), store.Filter{Limit: 1})
		if err != nil || events[0].DurationMS == nil || *events[0].DurationMS != 60_500 || events[0].TS != s.start.Add(14*time.Minute).UTC() {
			t.Errorf("%+v, %v", events[0], err)
		}
	}
}

func TestAFailedRollout(t *testing.T) {
	for _, window := range []time.Duration{0, 10 * time.Minute} {
		s := newFluxStory(t, window)
		s.post(
			say{0, kust, "a", fine, finished},
			say{time.Minute, kust, "b", "Progressing", changedApi},
			say{2 * time.Minute, kust, "b", "HealthCheckFailed", "health check failed after 1m0s: timeout waiting for: [Deployment/shop/api status: 'InProgress']"},
			say{3 * time.Minute, kust, "b", "HealthCheckFailed", "health check failed after 30s: timeout waiting for: [Deployment/shop/api status: 'InProgress']"},
		)
		s.want("broken", "succeeded a Kustomization shop/api: already running", "failed b Kustomization shop/api: HealthCheckFailed")
		s.post(say{4 * time.Minute, kust, "b", fine, finished})
		s.want("by itself", "succeeded a Kustomization shop/api: already running", "failed b Kustomization shop/api: HealthCheckFailed", "succeeded b Kustomization shop/api: recovered")

		// What can't be built was never applied.
		s = newFluxStory(t, window)
		s.post(
			say{0, kust, "a", fine, finished},
			say{time.Minute, kust, "b", "BuildFailed", "kustomize build failed"},
			say{2 * time.Minute, kust, "c", fine, finished},
			say{3 * time.Minute, kust, "d", fine, finished},
		)
		s.want("a typo", "succeeded a Kustomization shop/api: already running", "failed b Kustomization shop/api: BuildFailed", "succeeded c Kustomization shop/api: recovered")
	}
}

// What repairs a Kustomization can be something that is no deploy by itself. The failure is
// over all the same, and somebody waits to hear that.
func TestWhatRepairsIsADeploy(t *testing.T) {
	for what, changed := range map[string]string{
		"where charts come from":     "HelmRepository/shop/charts created",
		"what a release reports too": "HelmRelease/shop/api configured",
	} {
		s := newFluxStory(t, 10*time.Minute)
		title := strings.Replace(strings.Replace(changed, "/shop/", " ", 1), "/", " ", 1)
		s.post(
			say{0, "HelmRelease/shop/api", "1.0.0", "InstallSucceeded", "Helm install succeeded"},
			say{time.Minute, kust, "a", fine, finished},
			say{2 * time.Minute, kust, "b", "BuildFailed", "kustomize build failed: no such file"},
			say{3 * time.Minute, kust, "c", "BuildFailed", "kustomize build failed: no such file"},
			say{4 * time.Minute, kust, "d", "Progressing", changed},
			say{5 * time.Minute, kust, "d", fine, finished},
			say{6 * time.Minute, kust, "e", "Progressing", changed},
			say{7 * time.Minute, kust, "e", fine, finished},
		)
		if got := s.ledger("deploy"); !slices.Equal(got, []string{
			"succeeded  HelmRelease shop/api: InstallSucceeded", "succeeded a Kustomization shop/api: already running",
			"failed b Kustomization shop/api: BuildFailed", "succeeded d Kustomization shop/api: " + title,
		}) {
			t.Errorf("%s: %q", what, got)
		}
	}
}

// Every commit to a shared repo is tried again where an earlier one broke something.
func TestStillFailing(t *testing.T) {
	const broken = "kustomize build failed: accumulating resources: '/tmp/kustomization-%d/app' doesn't exist"
	s := newFluxStory(t, 10*time.Minute)
	s.post(
		say{0, kust, "a", fine, finished},
		say{time.Minute, kust, "b", "BuildFailed", fmt.Sprintf(broken, 123)},
		say{2 * time.Minute, kust, "c", "BuildFailed", fmt.Sprintf(broken, 456)},
		say{3 * time.Minute, kust, "d", "BuildFailed", fmt.Sprintf(broken, 789)},
	)
	s.want("the same reason", "succeeded a Kustomization shop/api: already running", "failed b Kustomization shop/api: BuildFailed")
	if got := s.ledger("reconcile"); !slices.Equal(got, []string{"failed c Kustomization shop/api: BuildFailed", "failed d Kustomization shop/api: BuildFailed"}) {
		t.Errorf("asked for: %q", got)
	}
	s.post(
		say{4 * time.Minute, kust, "e", "BuildFailed", "kustomize build failed: invalid Kustomization"},
		say{5 * time.Minute, kust, "f", fine, finished},
	)
	s.want("another reason, and the end", "succeeded a Kustomization shop/api: already running", "failed b Kustomization shop/api: BuildFailed",
		"failed e Kustomization shop/api: BuildFailed", "succeeded f Kustomization shop/api: recovered")

	s = newFluxStory(t, 10*time.Minute)
	s.post(
		say{0, kust, "a", fine, finished},
		say{time.Minute, kust, "b", "BuildFailed", fmt.Sprintf(broken, 123)},
		say{2 * time.Minute, kust, "c", "BuildFailed", fmt.Sprintf(broken, 456)},
		say{3 * time.Minute, kust, "d", fine, finished},
	)
	s.want("the end after a repeat", "succeeded a Kustomization shop/api: already running", "failed b Kustomization shop/api: BuildFailed",
		"succeeded d Kustomization shop/api: recovered")
}

// Notifications get lost.
func TestOutcomeThatNeverCame(t *testing.T) {
	s := newFluxStory(t, 10*time.Minute)
	s.post(
		say{0, kust, "a", fine, finished},
		say{time.Minute, kust, "b", "Progressing", changedApi},
		say{5 * time.Minute, kust, "c", fine, finished},
	)
	s.want("c has it, too", "succeeded a Kustomization shop/api: already running", "succeeded b Kustomization shop/api: Deployment api configured")
	s.post(say{15 * time.Minute, kust, "c", fine, finished})
	if got := s.ledger("reconcile"); !slices.Equal(got, []string{"succeeded c Kustomization shop/api: nothing changed"}) {
		t.Errorf("then the other commit: %q", got)
	}

	s = newFluxStory(t, 10*time.Minute)
	s.post(
		say{0, kust, "a", fine, finished},
		say{time.Minute, kust, "b", "Progressing", changedApi},
		say{11 * time.Minute, kust, "b", fine, finished}, // the next interval
	)
	s.want("later", "succeeded a Kustomization shop/api: already running", "succeeded b Kustomization shop/api: Deployment api configured")
}

// Deliveries can overtake each other.
func TestOutcomeBeforeItsChanges(t *testing.T) {
	s := newFluxStory(t, 10*time.Minute)
	heard := s.st.Subscribe()
	defer s.st.Unsubscribe(heard)
	s.post(say{0, kust, "a", fine, finished}, say{time.Minute, kust, "b", fine, finished})
	s.want("no changes known", "succeeded a Kustomization shop/api: already running")
	for range 2 {
		s.post(say{time.Minute, kust, "b", "Progressing", changedApi})
		s.want("now they are", "succeeded a Kustomization shop/api: already running", "succeeded b Kustomization shop/api: Deployment api configured")
	}
	s.post(say{time.Minute, kust, "b", "Progressing", "Service/shop/old deleted"})
	s.want("and pruned", "succeeded a Kustomization shop/api: already running", "succeeded b Kustomization shop/api: Deployment api configured, Service old deleted")

	var last model.Event
	for len(heard) > 0 {
		last = <-heard
	}
	if last.Kind != model.KindDeploy || !strings.Contains(last.Title, "Service old deleted") {
		t.Errorf("an open page heard last of %+v", last)
	}
}

// Whoever changes objects by hand has them changed back, at the same commit.
func TestChangedBack(t *testing.T) {
	s := newFluxStory(t, 10*time.Minute)
	s.post(say{0, kust, "a", "Progressing", changedApi}, say{0, kust, "a", fine, finished})
	for i := range 5 { // something in the cluster changes it every time
		at := time.Duration(i+1) * 10 * time.Minute
		s.post(say{at, kust, "a", "Progressing", changedApi}, say{at, kust, "a", fine, finished})
	}
	s.want("once", "succeeded a Kustomization shop/api: Deployment api configured", "succeeded a Kustomization shop/api: Deployment api configured, at the same commit")

	// helm-controller says so itself, in two events of the same second.
	const release, state = "HelmRelease/shop/api", "Cluster state of release shop/api.v2 has "
	s = newFluxStory(t, 10*time.Minute)
	s.post(say{0, release, "1.0.0", "UpgradeSucceeded", "Helm upgrade succeeded"})
	for i := range 3 {
		at := time.Duration(i+1) * 10 * time.Minute
		s.post(
			say{at, release, "", "DriftDetected", state + "drifted from the desired state:\nDeployment/shop/api changed (0 additions, 1 changes, 0 removals)"},
			say{at, release, "1.0.0", "DriftCorrected", state + "been corrected:\nDeployment/shop/api configured"},
		)
	}
	s.want("drift", "succeeded  HelmRelease shop/api: UpgradeSucceeded", "succeeded  HelmRelease shop/api: Deployment api changed outside of git, undone")
	if got := s.ledger("manual"); len(got) != 1 {
		t.Errorf("that is no deploy: %q", got)
	}
}

// What somebody deploys with kubectl or Helm runs until Flux puts back its own version.
// wtc has to know of that every time, or it would say that the other one still runs.
func TestPutBackAfterADeployByHand(t *testing.T) {
	byHand := func(s *fluxStory, after time.Duration, cluster string) {
		t.Helper()
		ev := &model.Event{
			ID: model.NewID(), TS: s.start.Add(after), IngestedAt: time.Now(), Source: model.SourceKubectl, Kind: model.KindDeploy,
			Status: model.StatusSucceeded, Env: "dev", Cluster: cluster, Namespace: "elsewhere", Service: "api", Artifact: "acme/api:hotfix",
			Title: "kubectl set image deploy/api", DedupKey: "local:" + after.String(),
		}
		if _, _, err := s.st.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	runs := func(s *fluxStory) string {
		t.Helper()
		latest, err := s.st.LatestSucceededDeploys(t.Context(), []string{"dev"}, time.Time{}, store.AggScope{})
		if err != nil || len(latest) != 1 {
			t.Fatal(latest, err)
		}
		return fmt.Sprintf("%s %s %s", latest[0].Source, latest[0].Ref[:min(1, len(latest[0].Ref))], latest[0].Artifact)
	}
	const minute = time.Minute

	s := newFluxStory(t, 10*minute)
	s.post(say{0, kust, "a", "Progressing", changedApi}, say{0, kust, "a", fine, finished})
	for i := range 3 {
		at := time.Duration(i+1) * 20 * minute
		byHand(s, at, "")
		if got := runs(s); got != "kubectl  acme/api:hotfix" {
			t.Fatalf("after it was deployed by hand, %s runs", got)
		}
		s.post(say{at + minute, kust, "a", "Progressing", changedApi}, say{at + minute, kust, "a", fine, finished})
		if got := runs(s); got != "flux a " {
			t.Errorf("after Flux put it back for the %d. time, %s runs", i+1, got)
		}
	}
	byHand(s, 90*minute, "another")
	s.post(say{91 * minute, kust, "a", "Progressing", changedApi}, say{91 * minute, kust, "a", fine, finished})
	if got := s.ledger(); len(got) != 8 {
		t.Errorf("what happens on another cluster doesn't matter here: %q", got)
	}

	const release, state = "HelmRelease/shop/api", "Cluster state of release shop/api.v2 has "
	s = newFluxStory(t, 10*minute)
	s.post(
		say{0, kust, "a", "Progressing", "HelmRelease/shop/api configured"},
		say{0, release, "1.0.0", "UpgradeSucceeded", "Helm upgrade succeeded for release shop/api.v2 with chart backend@1.0.0"},
	)
	for i := range 3 {
		at := time.Duration(i+1) * 20 * minute
		byHand(s, at, "dev")
		s.post(
			say{at + minute, release, "", "DriftDetected", state + "drifted from the desired state:\nDeployment/shop/api changed (0 additions, 1 changes, 0 removals)"},
			say{at + minute, release, "1.0.0", "DriftCorrected", state + "been corrected:\nDeployment/shop/api configured"},
		)
		if got := runs(s); got != "flux a api@1.0.0" {
			t.Errorf("after Flux corrected it for the %d. time, %s runs", i+1, got)
		}
	}
	if got := s.ledger("manual"); len(got) != 3 {
		t.Errorf("what somebody changed: %q", got)
	}
	s.post(say{70 * minute, release, "1.1.0", "UpgradeFailed", "Helm upgrade failed for release shop/api.v3 with chart backend@1.1.0: timed out"})
	byHand(s, 80*minute, "dev")
	s.post(
		say{81 * minute, release, "", "DriftDetected", state + "drifted from the desired state:\nDeployment/shop/api changed (0 additions, 1 changes, 0 removals)"},
		say{81 * minute, release, "1.0.0", "DriftCorrected", state + "been corrected:\nDeployment/shop/api configured"},
	)
	if got := runs(s); got != "flux a api@1.0.0" {
		t.Errorf("after an upgrade that failed, %s runs", got)
	}
	if got := s.ledger("deploy"); len(got) != 11 || got[len(got)-1] != "succeeded a HelmRelease shop/api: Deployment api changed outside of git, undone" {
		t.Errorf("deploys: %q", got)
	}
}

// Flux doesn't say twice within five minutes that it configured a Deployment. That it finished
// a reconcile it does say, so one that began after a change by hand undid it.
func TestPutBackWithoutAWord(t *testing.T) {
	const minute = time.Minute
	took := func(d string) string { return "Reconciliation finished in " + d + ", next run in 1m0s" }
	byHand := func(s *fluxStory, after time.Duration, details map[string]any) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"source": "kubectl", "kind": "rollback", "status": "succeeded", "env": "dev", "service": "api", "artifact": "acme/api:before",
			"title": "kubectl rollout undo deploy/api", "ts": s.start.Add(after).Format(time.RFC3339), "dedup_key": "local:" + after.String(), "details": details,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp, answer := doRequest(t, http.MethodPost, s.url+"/ingest/generic", testToken, body); resp.StatusCode != http.StatusCreated {
			t.Fatalf("%d %s", resp.StatusCode, answer)
		}
	}
	const undo, back = "succeeded  kubectl rollout undo deploy/api", "succeeded a Kustomization shop/api: put its own version back"
	managed := map[string]any{"managed_by": kust}
	deployed := func(window time.Duration) *fluxStory {
		s := newFluxStory(t, window)
		s.post(say{0, kust, "a", "Progressing", changedApi}, say{0, kust, "a", fine, took("5.1s")}, say{minute, kust, "a", fine, took("110ms")})
		return s
	}
	const deploy = "succeeded a Kustomization shop/api: Deployment api configured"

	for _, window := range []time.Duration{0, 10 * minute} {
		s := deployed(window)
		byHand(s, 90*time.Second, managed)
		s.post(say{92 * time.Second, kust, "a", fine, took("5.1s")})
		s.want("a reconcile that was under way", deploy, undo)
		s.post(say{2 * minute, kust, "a", fine, took("5.1s")})
		s.want("the next one", deploy, undo, back)
		s.post(say{3 * minute, kust, "a", fine, took("110ms")}, say{4 * minute, kust, "b", fine, took("120ms")})
		s.want("those after it", deploy, undo, back)

		byHand(s, 5*minute, managed)
		s.post(say{6 * minute, kust, "c", fine, took("5.1s")})
		s.want("with another commit", deploy, undo, back, undo, strings.Replace(back, " a ", " c ", 1))
		latest, err := s.st.LatestSucceededDeploys(t.Context(), []string{"dev"}, time.Time{}, store.AggScope{})
		if err != nil || len(latest) != 1 || latest[0].Source != model.SourceFlux || latest[0].DurationMS == nil || *latest[0].DurationMS != 5100 {
			t.Errorf("it runs %+v, %v", latest, err)
		}
	}

	s := deployed(0)
	s.uneventful(2 * minute)
	byHand(s, 10*minute, managed)
	s.post(say{11 * minute, kust, "a", fine, took("5.1s")})
	if got := s.ledger("deploy", "rollback"); !slices.Equal(got, []string{deploy, undo, back}) {
		t.Errorf("after many commits: %q", got)
	}

	for name, details := range map[string]map[string]any{
		"nobody knows what Flux applies": nil,
		"another object applies it":      {"managed_by": "Kustomization/shop/other"},
		"not the name of one":            {"managed_by": 7},
	} {
		s := deployed(0)
		byHand(s, 90*time.Second, details)
		s.post(say{2 * minute, kust, "a", fine, took("5.1s")}, say{3 * minute, kust, "a", fine, "Applied in no time"})
		s.want(name, deploy, undo)
	}

	s = deployed(0)
	byHand(s, 90*time.Second, managed)
	s.post(say{2 * minute, kust, "a", fine, "Applied in no time"})
	s.want("when it began isn't known", deploy, undo)
	s.post(say{3 * minute, kust, "a", "Progressing", changedApi}, say{3 * minute, kust, "a", fine, took("5.1s")})
	s.want("Flux says it after all", deploy, undo, deploy+", at the same commit")

	s = deployed(0)
	const failed = "failed b Kustomization shop/api: HealthCheckFailed"
	s.post(say{2 * minute, kust, "b", "HealthCheckFailed", "health check failed after 30s: timeout waiting for: [Deployment/shop/api status: 'InProgress']"})
	byHand(s, 3*minute, managed)
	s.post(say{4 * minute, kust, "b", fine, took("5.1s")})
	s.want("a version that failed before", deploy, failed, undo, "succeeded b Kustomization shop/api: recovered")
}

// One change, one entry: a Kustomization that only applies a HelmRelease leaves the rest
// to it, if wtc hears of HelmReleases there.
func TestKustomizationOfAHelmRelease(t *testing.T) {
	const (
		release  = "HelmRelease/shop/api"
		applied  = "HelmRelease/shop/api configured"
		upgraded = "Helm upgrade succeeded for release shop/api.v2 with chart backend@1.0.0"
	)
	s := newFluxStory(t, 10*time.Minute)
	s.post(
		say{0, release, "1.0.0", "InstallSucceeded", "Helm install succeeded"},
		say{time.Minute, kust, "a", fine, finished},
		say{2 * time.Minute, kust, "b", "Progressing", applied},
	)
	s.want("applied", "succeeded  HelmRelease shop/api: InstallSucceeded", "succeeded a Kustomization shop/api: already running")
	s.post(
		say{2*time.Minute + 5*time.Second, release, "1.0.0", "UpgradeSucceeded", upgraded},
		say{2*time.Minute + 10*time.Second, kust, "b", fine, finished},
	)
	s.want("upgraded", "succeeded  HelmRelease shop/api: InstallSucceeded", "succeeded a Kustomization shop/api: already running", "succeeded b HelmRelease shop/api: UpgradeSucceeded")

	// It fails, and so does whoever waits for it.
	s.post(
		say{3 * time.Minute, kust, "c", "Progressing", applied},
		say{4 * time.Minute, release, "1.0.0", "UpgradeFailed", "Helm upgrade failed: context deadline exceeded"},
		say{4 * time.Minute, kust, "c", "HealthCheckFailed", "health check failed after 1m0s: failed early due to stalled resources"},
	)
	if got := s.ledger(); len(got) != 4 || got[3] != "failed c HelmRelease shop/api: UpgradeFailed" {
		t.Errorf("one failure: %q", got)
	}

	// What it changes itself is a deploy, also after a failure that wasn't its own.
	after := newFluxStory(t, 10*time.Minute)
	after.post(
		say{0, release, "1.0.0", "UpgradeFailed", "Helm upgrade failed: context deadline exceeded"},
		say{time.Minute, kust, "a", "Progressing", applied},
		say{2 * time.Minute, kust, "a", "HealthCheckFailed", "health check failed after 1m0s: failed early due to stalled resources"},
		say{3 * time.Minute, kust, "b", "Progressing", changedApi},
		say{4 * time.Minute, kust, "b", fine, finished},
	)
	after.want("blamed on the release", "failed  HelmRelease shop/api: UpgradeFailed", "succeeded b Kustomization shop/api: Deployment api configured")

	// Nobody but the Kustomization knows that it hangs.
	s.post(
		say{10 * time.Minute, release, "1.0.0", "UpgradeSucceeded", upgraded},
		say{10 * time.Minute, kust, "c", fine, finished},
		say{11 * time.Minute, kust, "d", "Progressing", applied},
		say{12 * time.Minute, kust, "d", "HealthCheckFailed", "health check failed after 1m0s: timeout waiting for: [HelmRelease/shop/api status: 'InProgress']"},
	)
	if got := s.ledger(); got[len(got)-1] != "failed d Kustomization shop/api: HealthCheckFailed" {
		t.Errorf("a hanging release: %q", got)
	}

	// An Alert that leaves out HelmReleases.
	s = newFluxStory(t, 10*time.Minute)
	s.post(say{0, kust, "a", "Progressing", applied}, say{time.Minute, kust, "a", fine, finished})
	s.want("nobody else to tell", "succeeded a Kustomization shop/api: HelmRelease api configured")

	// The first of a namespace, which reports before its Kustomization is done.
	s = newFluxStory(t, 10*time.Minute)
	s.post(
		say{0, kust, "a", "Progressing", "HelmRelease/shop/api created"},
		say{time.Second, release, "1.0.0", "InstallSucceeded", "Helm install succeeded"},
		say{2 * time.Second, kust, "a", fine, finished},
	)
	s.want("installed", "succeeded a HelmRelease shop/api: InstallSucceeded")
}

// Where Flux gets its commits from, what it commits and whom it tells is no version of
// anything.
func TestChangedSetup(t *testing.T) {
	s := newFluxStory(t, 10*time.Minute)
	s.post(
		say{0, kust, "a", fine, finished},
		say{time.Minute, kust, "b", "Progressing", "GitRepository/shop/api configured\nHelmRepository/shop/charts created"},
		say{2 * time.Minute, kust, "b", fine, finished},
		say{3 * time.Minute, kust, "c", "Progressing", "ImageUpdateAutomation/shop/images configured"},
		say{4 * time.Minute, kust, "c", fine, finished},
	)
	if got := s.ledger("config_change"); !slices.Equal(got, []string{
		"succeeded b Kustomization shop/api: GitRepository api configured, HelmRepository charts created",
		"succeeded c Kustomization shop/api: ImageUpdateAutomation images configured",
	}) {
		t.Errorf("%q", got)
	}
}

func TestChangesOutOfScope(t *testing.T) {
	ts, st := newScopedFluxServer(t, "HelmRelease")
	body := fluxFixture(t, "kustomization_changed_deployment.json")
	if resp, rbody := postFlux(t, ts.URL, body, fluxSign(body)); resp.StatusCode != http.StatusAccepted || !strings.Contains(string(rbody), "filtered") {
		t.Errorf("%d %s", resp.StatusCode, rbody)
	}
	if events, _, err := st.ListEvents(t.Context(), store.Filter{}); err != nil || len(events) != 0 {
		t.Errorf("%+v, %v", events, err)
	}
}

// A source that fails is no failed deploy, and what comes of it deploys something itself.
func TestAnImageAutomationThatFails(t *testing.T) {
	const shop, why = "ImageUpdateAutomation/shop/api-token", "failed to update source: failed to push to remote: authorization failed"
	for _, window := range []time.Duration{0, 10 * time.Minute} {
		s := newFluxStory(t, window)
		s.post(
			say{0, shop, "", "Succeeded", "repository up-to-date"},
			say{time.Second, shop, "", "GitOperationFailed", why},
			say{2 * time.Minute, shop, "", "GitOperationFailed", why},
			say{3 * time.Minute, shop, "", "Succeeded", "repository up-to-date"},
			say{4 * time.Minute, shop, "", "GitOperationFailed", why},
			say{5 * time.Minute, shop, "", "Succeeded", "pushed commit 'af10abe' to branch 'main'\nupdate"},
			say{6 * time.Minute, shop, "", "Succeeded", "pushed commit 'bf10abe' to branch 'main'\nupdate"},
		)
		s.want("what it did", "succeeded a Image automation pushed af10abe", "succeeded b Image automation pushed bf10abe")
		if got := s.ledger("reconcile"); !slices.Equal(got, []string{
			"failed  ImageUpdateAutomation shop/api-token: GitOperationFailed, 2 times",
			"succeeded  ImageUpdateAutomation shop/api-token: Succeeded",
			"failed  ImageUpdateAutomation shop/api-token: GitOperationFailed",
		}) {
			t.Errorf("asked for: %q", got)
		}
	}
}

func TestASourceThatFails(t *testing.T) {
	const repo, why = "GitRepository/shop/api", "failed to checkout and determine revision: "
	for _, window := range []time.Duration{0, 10 * time.Minute} {
		s := newFluxStory(t, window)
		s.post(
			say{0, repo, "a", "NewArtifact", "stored artifact for commit 'one'"},
			say{time.Minute, repo, "", "GitOperationFailed", why + "timeout"},
			say{time.Minute, repo, "", "GitOperationFailed", why + "timeout"}, // sent again
			say{7 * time.Minute, repo, "", "GitOperationFailed", why + "timeout"},
			say{13 * time.Minute, repo, "", "AuthenticationFailed", why + "password=hunter22"},
		)
		s.want("no deploys")
		if got := s.ledger("reconcile"); !slices.Equal(got, []string{"failed  GitRepository shop/api: GitOperationFailed, 3 times"}) {
			t.Errorf("asked for: %q", got)
		}
		e, err := s.st.LatestByKey(t.Context(), "flux:dev:"+repo+":", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if a := e.Attempts(); !e.TS.Equal(s.start.Add(time.Minute)) || !a.Last.Equal(s.start.Add(13*time.Minute)) || !strings.HasPrefix(a.LastMessage, why) || strings.Contains(a.LastMessage, "hunter22") {
			t.Errorf("%s, %+v", e.TS, a)
		}
		s.post(say{14 * time.Minute, repo, "a", "Succeeded", "stored artifact for commit 'one'"}, say{20 * time.Minute, repo, "", "GitOperationFailed", why + "timeout"})
		if got := s.ledger("reconcile"); len(got) != 3 || got[2] != "failed  GitRepository shop/api: GitOperationFailed" {
			t.Errorf("once more: %q", got)
		}
		s.post(say{21 * time.Minute, repo, "a", "Succeeded", "stored artifact for commit 'one'"})
		if got := s.ledger("reconcile"); len(got) != 4 || got[3] != "succeeded  GitRepository shop/api: Succeeded" {
			t.Errorf("and it works again: %q", got)
		}
	}
}
