package flux

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestAppliedBy(t *testing.T) {
	object := func(namespace, name string) Object { return Object{namespace, name} }
	for fixture, want := range map[string]*Applied{
		"kustomization_changed_release.json": {
			Cluster: "staging", Kustomization: "flux-system/apps", Ref: "1ad2677512197d24ac454990f0a8eed19db53834",
			At: time.Date(2026, 12, 26, 12, 58, 48, 0, time.UTC), Releases: []Object{object("apps", "api")},
		},
		"kustomization_changed_values.json": {
			Cluster: "staging", Kustomization: "flux-system/apps", Ref: "adaf4b96ad15",
			At: time.Date(2026, 12, 26, 13, 9, 50, 0, time.UTC), Values: []string{"apps"},
		},
		"kustomization_changed_release_partly.json": {
			Cluster: "staging", Kustomization: "flux-system/apps", Ref: "f03bbbfac3b6",
			At: time.Date(2026, 12, 26, 13, 11, 37, 0, time.UTC), Partly: true,
		},
		"kustomization_deleted_release.json": {
			Cluster: "staging", Kustomization: "flux-system/apps", Ref: "256548448aae",
			At: time.Date(2026, 12, 26, 13, 10, 36, 0, time.UTC), Deleted: []Object{object("apps", "fast")},
		},
		"kustomization_health_passed.json": {
			Cluster: "hera", Kustomization: "hera/infra-cert", Ref: "f6f682167f98",
			At: time.Date(2026, 12, 26, 16, 24, 5, 0, time.UTC), Ready: true,
		},
		"kustomization_reconcile_succeeded.json": nil,
		"kustomization_artifact_failed.json":     nil,
		"helmrelease_upgrade_same_chart.json":    nil,
	} {
		got := AppliedBy(loadEvent(t, fixture))
		if got == nil || want == nil {
			if got != want {
				t.Errorf("%s: %+v, want %+v", fixture, got, want)
			}
			continue
		}
		if got.Cluster != want.Cluster || got.Kustomization != want.Kustomization || !strings.HasPrefix(got.Ref, want.Ref) || !got.At.Equal(want.At) ||
			!slices.Equal(got.Releases, want.Releases) || !slices.Equal(got.Deleted, want.Deleted) || !slices.Equal(got.Values, want.Values) || got.Partly != want.Partly || got.Ready != want.Ready {
			t.Errorf("%s: %+v, want %+v", fixture, got, want)
		}
	}
}

func TestAppliedByNamesEveryObject(t *testing.T) {
	fe := loadEvent(t, "kustomization_changed_release.json")
	fe.Message = "Namespace/apps created\nConfigMap/apps/values configured\nSecret/apps/more created\nHelmRelease/apps/api configured\nHelmRelease/shop/web created\nDeployment/apps/x configured\nHelmRelease/apps/old deleted"
	a := AppliedBy(fe)
	if !slices.Equal(a.Releases, []Object{{"apps", "api"}, {"shop", "web"}}) || !slices.Equal(a.Deleted, []Object{{"apps", "old"}}) || !slices.Equal(a.Values, []string{"apps"}) {
		t.Errorf("%+v", a)
	}
	// Nothing was applied, or it isn't known from which commit.
	fe.Severity, fe.Reason, fe.Message = "error", "ReconciliationFailed", `HelmRelease/apps/api dry-run failed: failed to create typed patch object`
	if a := AppliedBy(fe); a != nil {
		t.Errorf("a dry run applies nothing: %+v", a)
	}
	fe = loadEvent(t, "kustomization_changed_release.json")
	fe.Metadata["revision"] = "latest@sha256:8d5a5bb4a6d1c5bcbb3d5a3b9d2b5a3c1a5e8a94b0ad1e3b7e6a1f0c9d8e7f6a"
	if a := AppliedBy(fe); a != nil {
		t.Errorf("no commit: %+v", a)
	}
}

// What Flux reported in a real cluster, as steps: commits that a Kustomization applied,
// and what helm-controller did.
func TestReleaseCommits(t *testing.T) {
	const (
		change  = "change"  // the commit changed the HelmRelease
		values  = "values"  // it changed a ConfigMap in its namespace
		partly  = "partly"  // applying it failed halfway
		ready   = "ready"   // all that it applied is up to date
		elapsed = "elapsed" // a minute passes
		hours   = "hours"   // two hours pass
	)
	for name, tt := range map[string]struct {
		steps []string // the word above and a commit, or a Helm action (and @ the chart's commit, or < the seconds it took, and ! for another reason)
		want  []string // the commit of every action, oldest first
	}{
		"each upgrade has its commit": {
			[]string{change + " a", "InstallSucceeded", change + " b", "UpgradeSucceeded"},
			[]string{"a", "b"},
		},
		"nothing known before the first change": {
			[]string{"UpgradeSucceeded", elapsed, change + " a", "UpgradeSucceeded"},
			[]string{"", "a"},
		},
		"a failure is the commit's, too": {
			[]string{change + " a", "UpgradeSucceeded", change + " b", "UpgradeFailed", elapsed, "UpgradeFailed", change + " c", "UpgradeSucceeded"},
			[]string{"a", "b", "b", "c"},
		},
		"a rollback goes back to what worked": {
			[]string{change + " a", "InstallSucceeded", change + " b", "UpgradeFailed", "RollbackSucceeded", "UpgradeFailed", "RollbackSucceeded"},
			[]string{"a", "b", "a", "b", "a"},
		},
		"a test is about what runs": {
			[]string{change + " a", "InstallSucceeded", "TestSucceeded", "TestFailed"},
			[]string{"a", "a", "a"},
		},
		"a fix lands while the broken one still fails": {
			[]string{change + " a", "InstallSucceeded", change + " b", change + " c", "UpgradeFailed", elapsed, "UpgradeSucceeded"},
			[]string{"a", "", "c"},
		},
		"two commits, one upgrade": {
			[]string{change + " a", "InstallSucceeded", change + " b", change + " c", "UpgradeSucceeded", elapsed, change + " d", "UpgradeSucceeded"},
			[]string{"a", "", "d"},
		},
		"a third right after": {
			[]string{change + " a", change + " b", "UpgradeFailed", "UpgradeSucceeded", change + " c", "UpgradeSucceeded"},
			[]string{"", "b", "c"},
		},
		"the upgrade is reported first": {
			[]string{change + " a", "InstallSucceeded", elapsed, "UpgradeSucceeded", change + " b", elapsed, change + " c", "UpgradeSucceeded"},
			[]string{"a", "b", "c"},
		},
		"the install is reported first": {
			[]string{"InstallSucceeded", change + " a", "TestSucceeded"},
			[]string{"a", "a"},
		},
		"the failure is reported first": {
			[]string{change + " a", "InstallSucceeded", elapsed, "UpgradeFailed", change + " b", "RollbackSucceeded", "UpgradeFailed"},
			[]string{"a", "b", "a", "b"},
		},
		"a retry and then the fix": {
			[]string{change + " a", "InstallSucceeded", change + " b", "UpgradeFailed", elapsed, "UpgradeFailed", change + " c", "UpgradeSucceeded"},
			[]string{"a", "b", "b", "c"},
		},
		"values from a ConfigMap": {
			[]string{change + " a", "InstallSucceeded", values + " b", "UpgradeSucceeded", elapsed, "UpgradeSucceeded", values + " c", elapsed},
			[]string{"a", "b", "c"},
		},
		"another ConfigMap changes": {
			[]string{change + " a", "InstallSucceeded", values + " b", elapsed, change + " c", "UpgradeSucceeded"},
			[]string{"a", "c"},
		},
		"and one during the upgrade": {
			[]string{change + " a", values + " b", "InstallSucceeded", elapsed, "UpgradeSucceeded"},
			[]string{"", "b"},
		},
		"a change that needs no upgrade, and then values": {
			[]string{change + " a", "InstallSucceeded", change + " b", elapsed, values + " c", "UpgradeSucceeded", elapsed, change + " d", "UpgradeSucceeded"},
			[]string{"a", "", "d"},
		},
		"values long after a change that needed no upgrade": {
			[]string{change + " a", "InstallSucceeded", change + " b", hours, values + " c", "UpgradeSucceeded"},
			[]string{"a", "c"},
		},
		"a change long after one that needed no upgrade": {
			[]string{change + " a", "InstallSucceeded", change + " b", hours, change + " c", "UpgradeSucceeded"},
			[]string{"a", "c"},
		},
		"the same, with the upgrade reported first": {
			[]string{change + " a", "InstallSucceeded", change + " b", hours, "UpgradeSucceeded", values + " c", elapsed, "TestSucceeded"},
			[]string{"a", "c", "c"},
		},
		"another change after one that needed no upgrade": {
			[]string{change + " a", "InstallSucceeded", change + " b", ready + " b", elapsed, change + " c", "UpgradeSucceeded"},
			[]string{"a", "c"},
		},
		"values that needed none, either": {
			[]string{change + " a", "InstallSucceeded", change + " b", values + " c", ready + " c", change + " d", "UpgradeSucceeded"},
			[]string{"a", "d"},
		},
		"ready before the upgrade is reported": {
			[]string{change + " a", "InstallSucceeded", change + " b", ready + " b", "UpgradeSucceeded"},
			[]string{"a", "b"},
		},
		"an earlier commit was ready": {
			[]string{change + " a", "InstallSucceeded", change + " b", change + " c", ready + " b", "UpgradeSucceeded"},
			[]string{"a", ""},
		},
		"applied halfway": {
			[]string{change + " a", "InstallSucceeded", partly + " b", "UpgradeSucceeded"},
			[]string{"a", "b"},
		},
		"a chart from git changes": {
			[]string{change + " a", "InstallSucceeded@c1", elapsed, "UpgradeSucceeded@c2", "TestSucceeded@c2"},
			[]string{"a", "c2", "c2"},
		},
		"it changes, and then the release": {
			[]string{change + " a", "InstallSucceeded@c1", "UpgradeSucceeded@c2", change + " b", "UpgradeSucceeded@c2", elapsed, "UpgradeSucceeded@c3"},
			[]string{"a", "c2", "b", "c3"},
		},
		"it breaks, and is retried and repaired": {
			[]string{change + " a", "InstallSucceeded@c1", "UpgradeFailed@c2", "RollbackSucceeded@c1", "UpgradeFailed@c2", "RollbackSucceeded@c1", "UpgradeSucceeded@c3"},
			[]string{"a", "c2", "a", "c2", "a", "c3"},
		},
		"it goes back": {
			[]string{change + " a", "InstallSucceeded@c1", "UpgradeSucceeded@c2", "UpgradeSucceeded@c1"},
			[]string{"a", "c2", "c1"},
		},
		"it changes while two commits wait": {
			[]string{change + " a", "InstallSucceeded@c1", change + " b", change + " d", "UpgradeSucceeded@c2"},
			[]string{"a", "c2"},
		},
		"it changes long after a commit that needed no upgrade": {
			[]string{change + " a", "InstallSucceeded@c1", change + " b", hours, "UpgradeSucceeded@c2"},
			[]string{"a", "c2"},
		},
		"nothing but the chart is known": {
			[]string{"UpgradeSucceeded@c1", elapsed, "UpgradeFailed@c1", "UpgradeSucceeded@c2"},
			[]string{"c1", "c1", "c2"},
		},
		"chart and release in one repo": {
			[]string{change + " aaaa", "InstallSucceeded@aa", change + " bbbb", "UpgradeSucceeded@aa", "UpgradeSucceeded@bb", elapsed, "UpgradeSucceeded@cc"},
			[]string{"aaaa", "bbbb", "bb", "cc"},
		},
		"in one repo, with the upgrade reported first": {
			[]string{change + " aaaa", "InstallSucceeded@aa", elapsed, "UpgradeSucceeded@bb", change + " bbbb", "UpgradeSucceeded@bb", elapsed, "UpgradeSucceeded@cc"},
			[]string{"aaaa", "bb", "bb", "cc"},
		},
		"in one repo, with one upgrade for both": {
			[]string{change + " aaaa", "InstallSucceeded@aa", elapsed, "UpgradeSucceeded@bb", change + " bbbb", elapsed, "UpgradeSucceeded@cc"},
			[]string{"aaaa", "bb", "cc"},
		},
		"the release's upgrade is reported first": {
			[]string{change + " a", "InstallSucceeded@c1", "UpgradeSucceeded@c2", elapsed, "UpgradeSucceeded@c2", change + " b", elapsed, "UpgradeSucceeded@c3"},
			[]string{"a", "c2", "b", "c3"},
		},
		"a fix lands during a retry": {
			[]string{change + " a", "InstallSucceeded", change + " b", "UpgradeFailed", elapsed, elapsed, change + " c", "UpgradeFailed<30", "UpgradeSucceeded"},
			[]string{"a", "b", "b", "c"},
		},
		"right after it began": {
			[]string{change + " a", "InstallSucceeded", change + " b", "UpgradeFailed", elapsed, change + " c", "UpgradeFailed<5", "UpgradeSucceeded"},
			[]string{"a", "b", "b", "c"},
		},
		"the next version fails at once, and is reported late": {
			[]string{change + " a", "InstallSucceeded", change + " b", "UpgradeFailed", elapsed, change + " c", "UpgradeFailed<5!"},
			[]string{"a", "b", "c"},
		},
		"a fix lands during the first attempt": {
			[]string{change + " a", "InstallSucceeded", change + " b", elapsed, change + " c", "UpgradeFailed<30", "UpgradeSucceeded"},
			[]string{"a", "b", "c"},
		},
		"right after that began": {
			[]string{change + " a", "InstallSucceeded", change + " b", elapsed, change + " c", "UpgradeFailed<5", "UpgradeSucceeded"},
			[]string{"a", "b", "c"},
		},
		"two of them do": {
			[]string{change + " a", "InstallSucceeded", change + " b", "UpgradeFailed", elapsed, elapsed, change + " c", change + " d", "UpgradeFailed<30", "UpgradeFailed<0"},
			[]string{"a", "b", "b", "d"},
		},
		"three of them do": {
			[]string{change + " a", "InstallSucceeded", change + " b", elapsed, change + " c", change + " d", "UpgradeFailed<50", "UpgradeFailed<0"},
			[]string{"a", "", "d"},
		},
		"it fails after both were there": {
			[]string{change + " a", "InstallSucceeded", change + " b", change + " c", elapsed, "UpgradeFailed<30", "UpgradeSucceeded"},
			[]string{"a", "c", "c"},
		},
		"values land during a retry": {
			[]string{change + " a", "InstallSucceeded", change + " b", "UpgradeFailed", elapsed, elapsed, values + " c", "UpgradeFailed<30", "UpgradeSucceeded"},
			[]string{"a", "b", "b", "c"},
		},
		"values land during the first attempt": {
			[]string{change + " a", "InstallSucceeded", change + " b", elapsed, values + " c", "UpgradeFailed<30", "UpgradeSucceeded"},
			[]string{"a", "b", "c"},
		},
		"a fix of the release lands during a retry with another chart": {
			[]string{change + " a", "InstallSucceeded@c1", "UpgradeFailed@c2", elapsed, elapsed, change + " b", "UpgradeFailed<30@c2", "UpgradeSucceeded@c2"},
			[]string{"a", "c2", "c2", "b"},
		},
		"a second one does, and the first came with that chart": {
			[]string{change + " a", "InstallSucceeded@c1", change + " b", elapsed, change + " c", "UpgradeFailed<30@c2", "UpgradeSucceeded@c2"},
			[]string{"a", "b", "c"},
		},
		"values do, and it is retried": {
			[]string{change + " a", "InstallSucceeded@c1", elapsed, values + " b", "UpgradeFailed<30@c2", "UpgradeFailed<0@c2"},
			[]string{"a", "c2", "c2"},
		},
		"in one repo, the chart is there before its commit": {
			[]string{change + " aaaa", "InstallSucceeded@aa", elapsed, change + " bbbb", "UpgradeFailed<30@dd", change + " dddd", "UpgradeSucceeded@dd"},
			[]string{"aaaa", "dd", "dddd"},
		},
		"during the first attempt with it": {
			[]string{change + " a", "InstallSucceeded@c1", elapsed, change + " b", "UpgradeFailed<30@c2", "UpgradeSucceeded@c2"},
			[]string{"a", "c2", "b"},
		},
		"applied again": {
			[]string{change + " a", "InstallSucceeded", change + " a", "UpgradeSucceeded", elapsed, change + " b", "UpgradeSucceeded"},
			[]string{"a", "a", "b"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			at := testNow
			r := &model.Release{Cluster: "staging", Namespace: "apps", Name: "api"}
			var events []*model.Event
			var broken *model.Event
			for _, step := range tt.steps {
				at = at.Add(time.Second)
				word, ref, isCommit := strings.Cut(step, " ")
				switch {
				case step == elapsed:
					at = at.Add(time.Minute)
				case step == hours:
					at = at.Add(2 * time.Hour)
				case isCommit:
					a := &Applied{Ref: ref, At: at, Partly: word == partly, Ready: word == ready}
					switch word {
					case change:
						a.Releases = []Object{{"apps", "api"}}
					case values:
						a.Values = []string{"apps"}
					}
					if id := a.Note(r); id != "" {
						for _, e := range events {
							if e.ID == id {
								e.Ref = ref
							}
						}
					}
				default:
					e := &model.Event{ID: model.NewID(), TS: at, Status: model.StatusSucceeded}
					action, chart, _ := strings.Cut(step, "@")
					reason, took, logged := strings.Cut(action, "<")
					said := map[string]any{"message": "Helm upgrade failed for release apps/api with chart api@1.0.0: timeout"}
					if strings.HasSuffix(reason, "Failed") {
						e.Status = model.StatusFailed
					}
					if logged {
						took, other := strings.CutSuffix(took, "!")
						d, err := time.ParseDuration(took + "s")
						if err != nil {
							t.Fatal(err)
						}
						if other {
							said["message"] = "no such image"
						}
						said["message"] = fmt.Sprintf("%s\n\nLast Helm logs:\n\n%s: preparing upgrade: {}\n%s: done", said["message"],
							at.Add(-d).Format(time.RFC3339Nano), at.Format(time.RFC3339Nano))
					}
					if chart != "" {
						said["chart_commit"] = chart
					}
					e.Payload = mustPayload(said)
					if err := NameCommit(r, e, reason, broken); err != nil {
						t.Fatal(err)
					}
					if e.Status == model.StatusFailed {
						broken = e
					}
					events = append(events, e)
				}
			}
			var got []string
			for _, e := range events {
				got = append(got, e.Ref)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOldDeliveryChangesNothing(t *testing.T) {
	r := &model.Release{Namespace: "apps", Name: "api"}
	api := []Object{{"apps", "api"}}
	(&Applied{Ref: "a", At: testNow, Releases: api}).Note(r)
	(&Applied{Ref: "b", At: testNow.Add(time.Minute), Releases: api}).Note(r)
	before := *r
	if id := (&Applied{Ref: "a", At: testNow, Releases: api}).Note(r); id != "" || *r != before {
		t.Errorf("%+v, want %+v", *r, before)
	}
}

// A release's other states say nothing about a new version.
func TestReleaseStates(t *testing.T) {
	r := &model.Release{Namespace: "apps", Name: "api", Applied: "b", Waiting: 1, Running: "a", Last: "a"}
	before := *r
	drift := &model.Event{Status: model.StatusSucceeded}
	if err := NameCommit(r, drift, "DriftCorrected", nil); err != nil {
		t.Fatal(err)
	}
	broken := &model.Event{Status: model.StatusFailed}
	if err := NameCommit(r, broken, "ArtifactFailed", nil); err != nil {
		t.Fatal(err)
	}
	if drift.Ref != "a" || broken.Ref != "" || *r != before {
		t.Errorf("drift %q, broken %q, %+v", drift.Ref, broken.Ref, *r)
	}
}

// A release with a chart from git is made of two commits.
func TestManifestsOfAChartFromGit(t *testing.T) {
	r := &model.Release{Namespace: "apps", Name: "api"}
	at := testNow
	apply := func(ref string) {
		at = at.Add(time.Minute)
		(&Applied{Ref: ref, At: at, Releases: []Object{{"apps", "api"}}}).Note(r)
	}
	upgrade := func(chart, wantRef, wantManifests string) {
		t.Helper()
		at = at.Add(time.Minute)
		e := &model.Event{ID: model.NewID(), TS: at, Status: model.StatusSucceeded, Payload: `{"chart_commit":"` + chart + `","message":"m"}`}
		if err := NameCommit(r, e, "UpgradeSucceeded", nil); err != nil {
			t.Fatal(err)
		}
		if got, manifests := e.ChartFromGit(); e.Ref != wantRef || got != chart || manifests != wantManifests || !strings.Contains(e.Payload, `"message":"m"`) {
			t.Errorf("chart %s: ref %q, %s; want %q with manifests of %q", chart, e.Ref, e.Payload, wantRef, wantManifests)
		}
	}
	upgrade("c0", "c0", "") // before anything is known of the manifests
	apply("a")
	upgrade("c1", "a", "a")
	upgrade("c2", "c2", "a")
	upgrade("c2", "c2", "a")
	apply("b")
	upgrade("c2", "b", "b")
	apply("d")
	apply("e")
	upgrade("c3", "c3", "")
	early := &model.Event{Ref: "b", Payload: `{"chart_commit":"c2","manifests_commit":"a"}`} // its commit came later
	if _, manifests := early.ChartFromGit(); manifests != "b" {
		t.Errorf("manifests of %q", manifests)
	}
}
