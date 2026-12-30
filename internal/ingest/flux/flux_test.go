package flux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

const fixtureDir = "../../../testdata/flux"

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return raw
}

func loadEvent(t *testing.T, name string) *Event {
	t.Helper()
	fe, err := Parse(loadFixture(t, name))
	if err != nil {
		t.Fatalf("parse fixture %s: %v", name, err)
	}
	return fe
}

var testNow = time.Date(2026, 7, 13, 22, 0, 0, 0, time.UTC)

func TestGoldenKustomizationSucceeded(t *testing.T) {
	ev, facts, _ := Normalize(loadEvent(t, "kustomization_reconcile_succeeded.json"), testNow)
	if err := ev.Validate(); err != nil {
		t.Fatalf("invalid: %v", err)
	}
	if ev.Source != model.SourceFlux || ev.Kind != model.KindDeploy || ev.Status != model.StatusSucceeded {
		t.Errorf("source/kind/status = %s/%s/%s", ev.Source, ev.Kind, ev.Status)
	}
	if ev.Cluster != "dev" {
		t.Errorf("cluster = %q, want dev (Alert eventMetadata)", ev.Cluster)
	}
	if ev.Namespace != "flux-system" || ev.Actor != "flux" {
		t.Errorf("ns/actor = %q/%q", ev.Namespace, ev.Actor)
	}
	if ev.Ref != "46b93c870014ed9ee43488f0463b0f0744ac327c" {
		t.Errorf("ref = %q — must be the bare sha extracted from master@sha1:… for the where join", ev.Ref)
	}
	if ev.DedupKey != "flux:dev:Kustomization/flux-system/podinfo:master@sha1:46b93c870014ed9ee43488f0463b0f0744ac327c:ReconciliationSucceeded:2026-07-13T21:02:02Z" {
		t.Errorf("dedup = %q", ev.DedupKey)
	}
	if ev.Title != "Kustomization flux-system/podinfo: ReconciliationSucceeded" {
		t.Errorf("title = %q", ev.Title)
	}
	if !strings.Contains(ev.Payload, "Reconciliation finished") {
		t.Errorf("payload must carry the message: %q", ev.Payload)
	}
	if facts.Cluster != "dev" || facts.ObjectKind != "Kustomization" || facts.ObjectName != "podinfo" {
		t.Errorf("facts = %+v", facts)
	}
}

func TestGoldenKustomizationFailed(t *testing.T) {
	ev, _, _ := Normalize(loadEvent(t, "kustomization_artifact_failed.json"), testNow)
	if ev.Status != model.StatusFailed {
		t.Errorf("status = %s, want failed (severity error)", ev.Status)
	}
	if ev.Ref != "46b93c870014ed9ee43488f0463b0f0744ac327c" {
		t.Errorf("ref = %q — failures keep their revision", ev.Ref)
	}
	if !strings.Contains(ev.DedupKey, ":ArtifactFailed:") {
		t.Errorf("dedup = %q must include reason", ev.DedupKey)
	}
}

func TestGoldenHelmReleaseInstalled(t *testing.T) {
	ev, facts, _ := Normalize(loadEvent(t, "helmrelease_install_succeeded.json"), testNow)
	if ev.Status != model.StatusSucceeded || ev.Kind != model.KindDeploy {
		t.Errorf("kind/status = %s/%s", ev.Kind, ev.Status)
	}
	if ev.Ref != "" {
		t.Errorf("ref = %q — chart version is not a git sha", ev.Ref)
	}
	if ev.Artifact != "podinfo-helm@6.14.0" {
		t.Errorf("artifact = %q, want release@chart-version", ev.Artifact)
	}
	if facts.ObjectKind != "HelmRelease" || facts.ObjectName != "podinfo-helm" {
		t.Errorf("facts = %+v", facts)
	}
}

func TestGoldenHelmReleaseRolledBack(t *testing.T) {
	ev, _, _ := Normalize(loadEvent(t, "helmrelease_rollback.json"), testNow)
	if ev.Kind != model.KindRollback || ev.Status != model.StatusSucceeded || ev.Artifact != "rb@2.0.0" {
		t.Errorf("got %s %s of %q, want a succeeded rollback to rb@2.0.0", ev.Status, ev.Kind, ev.Artifact)
	}
	failed, _, _ := Normalize(loadEvent(t, "helmrelease_upgrade_failed.json"), testNow)
	if failed.Kind != model.KindDeploy || failed.Status != model.StatusFailed {
		t.Errorf("the upgrade before it: %s %s, want a failed deploy", failed.Status, failed.Kind)
	}
}

func TestProgressingDropped(t *testing.T) {
	// Reason string observed live on the demo stack; payload shape identical
	// to the captured success fixture.
	for _, reason := range []string{"Progressing", "ProgressingWithRetry"} {
		fe := loadEvent(t, "kustomization_reconcile_succeeded.json")
		fe.Reason = reason
		if ev, _, _ := Normalize(fe, testNow); ev != nil {
			t.Fatalf("%s must be dropped, got %+v", reason, ev)
		}
	}
}

func TestWaitsForDependency(t *testing.T) {
	for fixture, want := range map[string]model.Blocked{
		"kustomization_waits_for_dependency.json": {Object: "Kustomization/flux-system/waits"}, // it doesn't say for which
		"helmrelease_waits_for_dependency.json":   {Object: "HelmRelease/flux-system/shop", Reason: "dependency 'flux-system/redis' is not ready"},
		"helmrelease_dependency_missing.json": {
			Object: "HelmRelease/flux-system/orphan",
			Reason: `unable to get 'flux-system/rediss' dependency: helmreleases.helm.toolkit.fluxcd.io "rediss" not found`,
		},
		"kustomization_reconcile_succeeded.json": {},
	} {
		ev, facts, report := Normalize(loadEvent(t, fixture), testNow)
		if want.Object == "" {
			if report.Blocked != nil {
				t.Errorf("%s: %+v", fixture, report.Blocked)
			}
			continue
		}
		want.Cluster = "prod"
		if report.Blocked == nil || *report.Blocked != want {
			t.Errorf("%s: %+v, want %+v", fixture, report.Blocked, want)
		}
		if ev.Kind != model.KindReconcile || facts.ObjectName == "" || facts.Reason != "DependencyNotReady" {
			t.Errorf("%s: %+v, %+v", fixture, ev, facts)
		}
	}
	fe := loadEvent(t, "helmrelease_waits_for_dependency.json")
	fe.Message += ", password=hunter2"
	if _, _, report := Normalize(fe, testNow); strings.Contains(report.Blocked.Reason, "hunter2") {
		t.Errorf("not redacted: %q", report.Blocked.Reason)
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := Parse([]byte(`{"severity":"info"}`)); err == nil {
		t.Error("event without involvedObject must be rejected")
	}
	if _, err := Parse([]byte(`not json`)); err == nil {
		t.Error("non-JSON must be rejected")
	}
}

// A HelmRelease reports each Helm action once.
func TestHelmActionsAreNews(t *testing.T) {
	// Two upgrades to other values of the same chart version.
	v8, _, r8 := Normalize(loadEvent(t, "helmrelease_upgrade_v8.json"), testNow)
	v9, _, r9 := Normalize(loadEvent(t, "helmrelease_upgrade_v9.json"), testNow)
	if v8.Artifact != v9.Artifact {
		t.Fatalf("not the case this is about: %s, %s", v8.Artifact, v9.Artifact)
	}
	if v8.DedupKey == v9.DedupKey || r9.Repeats(v9, []model.Event{*v8}) != nil || r8.Action != "UpgradeSucceeded" {
		t.Errorf("one entry for two upgrades: %s; %+v", v8.DedupKey, r8)
	}
	again, _, _ := Normalize(loadEvent(t, "helmrelease_upgrade_v8.json"), testNow.Add(time.Hour))
	if again.DedupKey != v8.DedupKey {
		t.Errorf("a delivery sent twice has two keys: %s, %s", v8.DedupKey, again.DedupKey)
	}
}

func TestImageAutomation(t *testing.T) {
	fe := loadEvent(t, "image_automation_pushed.json")
	ev, facts, _ := Normalize(fe, testNow)
	if err := ev.Validate(); err != nil {
		t.Fatal(err)
	}
	if ev.Kind != model.KindPush || ev.Status != model.StatusSucceeded || ev.Ref != "af10abe" || ev.Title != "Image automation pushed af10abe: 6.7.1 -> 6.8.0" {
		t.Errorf("%s %s %q %q", ev.Kind, ev.Status, ev.Ref, ev.Title)
	}
	if !strings.Contains(ev.Payload, `"image_bumps":[{"old":"6.7.1","new":"6.8.0"}]`) || facts.ObjectName != "shop" {
		t.Errorf("payload %s, facts %+v", ev.Payload, facts)
	}

	// The commit message is up to the messageTemplate.
	for message, want := range map[string]string{
		"Update from image update automation":                                                    "",
		"Automated update\n\nChanges:\n- ghcr.io/acme/shop:1.0 -> ghcr.io/acme/shop:sha-aaa1111": `"old":"1.0","new":"sha-aaa1111"`,
		"localhost:5000/shop -> localhost:5000/store":                                            "", // no tags
	} {
		fe.Message = "pushed commit 'af10abe' to branch 'main'\n" + message
		ev, _, _ := Normalize(fe, testNow)
		if ev.Ref != "af10abe" || !strings.Contains(ev.Payload, want) || strings.Contains(ev.Payload, "image_bumps") != (want != "") {
			t.Errorf("%q: %s", message, ev.Payload)
		}
	}

}

// It pushed nothing, whether it failed or had nothing to do.
func TestImageAutomationWithoutACommit(t *testing.T) {
	const later = "2026-12-30T15:00:00Z"
	var last *model.Event
	for i, step := range []struct {
		fixture, at string
		news        bool
		attempts    int
	}{
		{"image_automation_up_to_date.json", "", false, 0}, // what a new one says first
		{"image_automation_failed.json", "", true, 0},
		{"image_automation_failed.json", later, false, 2},
		{"image_automation_up_to_date.json", later, true, 0},
		{"image_automation_up_to_date.json", later, false, 0},
		{"image_automation_failed.json", later, true, 0},
		{"image_automation_pushed.json", later, true, 0},
		{"image_automation_up_to_date.json", later, false, 0},
		{"image_automation_failed.json", later, true, 0},
	} {
		fe := loadEvent(t, step.fixture)
		if step.at != "" {
			fe.Timestamp, _ = time.Parse(time.RFC3339, step.at)
			fe.Timestamp = fe.Timestamp.Add(time.Duration(i) * time.Minute)
		}
		ev, _, report := Normalize(fe, testNow)
		if news := report.Settle(ev, last); news != step.news {
			t.Errorf("%d %s: news %v", i, step.fixture, news)
		}
		if pushed := step.fixture == "image_automation_pushed.json"; (ev.Kind == model.KindPush) != pushed || (ev.Ref != "") != pushed || !pushed && ev.Kind != model.KindReconcile {
			t.Errorf("%d %s: %s of %q", i, step.fixture, ev.Kind, ev.Ref)
		}
		if step.news {
			last = ev
		} else if report.FailsAgain(ev, last) {
			AddAttempt(last, ev)
		}
		if last != nil && last.Attempts().Times != step.attempts {
			t.Errorf("%d %s: tried %+v", i, step.fixture, last.Attempts())
		}
	}
}

func TestSuppressor(t *testing.T) {
	s := NewSuppressor(10 * time.Minute)
	t0 := testNow

	if s.Suppress("k1", "a", t0) {
		t.Fatal("first sighting must not be suppressed")
	}
	if !s.Suppress("k1", "a", t0.Add(time.Minute)) {
		t.Fatal("repeat within window must be suppressed")
	}
	if s.Suppress("k2", "a", t0.Add(time.Minute)) {
		t.Fatal("different key must not be suppressed")
	}
	if s.Suppress("k1", "a", t0.Add(11*time.Minute)) {
		t.Fatal("repeat after window must pass")
	}

	// Back to an earlier state within the window is news.
	if s.Suppress("k1", "b", t0.Add(12*time.Minute)) || s.Suppress("k1", "a", t0.Add(13*time.Minute)) {
		t.Fatal("a change of state must pass")
	}

	off := NewSuppressor(0)
	if off.Suppress("k1", "a", t0) {
		t.Fatal("window 0 disables suppression (first call)")
	}
	if off.Suppress("k1", "a", t0) {
		t.Fatal("window 0 disables suppression (repeat call)")
	}
}

// What a chart's version says about the git commit that it is from.
func TestChartCommit(t *testing.T) {
	for _, tt := range []struct{ version, digest, want string }{
		{"1.0.0+448665d2d977", "", "448665d2d977"},
		{"1.0.0+2ae8e60df6c3.1", "", "2ae8e60df6c3"}, // with valuesFiles
		{"1.0.0-rc.1+448665d2d977", "", "448665d2d977"},
		{"1.0.0+448665", "", ""},
		{"1.0.0+20261226", "", ""},
		{"1.0.0+3", "", ""}, // valuesFiles alone
		{"1.0.0", "", ""},
		{"2.0.0+1f4055af874f", "sha256:1f4055af874f1f1bb570f743e7bb03f878eeaceb6172740374a22cd488070823", ""},
	} {
		fe := loadEvent(t, "helmrelease_upgrade_same_chart.json")
		fe.Metadata["revision"] = tt.version
		if tt.digest != "" {
			fe.Metadata["oci-digest"] = tt.digest
		}
		ev, _, _ := Normalize(fe, testNow)
		// The number after the commit counts something else in every cluster.
		if got, _ := ev.ChartFromGit(); got != tt.want || ev.Artifact != "api@"+strings.TrimSuffix(tt.version, ".1") {
			t.Errorf("%s: %q from %s, want %q", tt.version, got, ev.Payload, tt.want)
		}
	}
	ev, _, _ := Normalize(loadEvent(t, "helmrelease_oci_upgraded.json"), testNow)
	if got, _ := ev.ChartFromGit(); got != "" {
		t.Errorf("a digest is no commit: %q", got)
	}
}
