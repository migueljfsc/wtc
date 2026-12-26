package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// What a real Flux sent about releases that broke, with every way to go on after that.
func TestRetriesAreOneDeploy(t *testing.T) {
	var deliveries []json.RawMessage
	if err := json.Unmarshal(fluxFixture(t, "sequence_retries.json"), &deliveries); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		// strategy: RetryOnFailure. The fix landed during the last retry.
		"web": {
			"succeeded 4898d98 InstallSucceeded",
			"failed 97586ff UpgradeFailed, 3 times until 22:29:27",
			"failed 895ab04 UpgradeFailed, 3 times until 22:37:30",
			"succeeded 59d557f UpgradeSucceeded",
		},
		// It never worked. Flux installs once and goes on with upgrades.
		"boot": {"failed 4898d98 InstallFailed, 4 times until 22:36:28", "succeeded 59d557f UpgradeSucceeded"},
		// remediation: { retries: 3 }
		"cart": {
			"succeeded 4898d98 InstallSucceeded",
			"failed 97586ff UpgradeFailed, 4 times until 22:29:34",
			"succeeded 4898d98 RollbackSucceeded, 4 times until 22:29:39",
			"succeeded 59d557f UpgradeSucceeded",
		},
		"mail": {"failed 4898d98 InstallFailed, 4 times until 22:27:37", "succeeded  UninstallSucceeded", "succeeded 59d557f UpgradeSucceeded"},
		// Nobody says which commit it is from.
		"loose": {"failed  InstallFailed, 3 times until 22:37:14"},
		// Every upgrade worked, and is what ran until its tests failed.
		"tests": {
			"succeeded 4898d98 InstallSucceeded", "succeeded 4898d98 TestSucceeded",
			"succeeded 97586ff UpgradeSucceeded", "failed 97586ff TestFailed", "succeeded 97586ff RollbackSucceeded",
			"succeeded 97586ff UpgradeSucceeded", "failed 97586ff TestFailed", "succeeded 97586ff RollbackSucceeded",
		},
	}
	for name, times := range map[string]int{"once": 1, "every delivery twice": 2} {
		t.Run(name, func(t *testing.T) {
			ts, st := newFluxTestServer(t, 0) // or the second one wouldn't get to the ledger
			for _, body := range deliveries {
				for range times {
					if resp, rbody := postFlux(t, ts.URL, body, fluxSign(body)); resp.StatusCode >= 300 {
						t.Fatalf("%s: %d %s", body, resp.StatusCode, rbody)
					}
				}
			}
			events, _, err := st.ListEvents(t.Context(), store.Filter{})
			if err != nil {
				t.Fatal(err)
			}
			got := map[string][]string{}
			for _, e := range slices.Backward(events) {
				object, what, _ := strings.Cut(e.Title, ": ")
				if kind, _, _ := strings.Cut(object, " "); kind != "HelmRelease" {
					continue
				}
				var said struct {
					Attempts int       `json:"attempts"`
					Last     time.Time `json:"last_attempt"`
				}
				if err := json.Unmarshal([]byte(e.Payload), &said); err != nil {
					t.Fatal(err)
				}
				if said.Attempts > 0 {
					what += " until " + said.Last.Format(time.TimeOnly)
				}
				service := object[strings.LastIndex(object, "/")+1:]
				got[service] = append(got[service], fmt.Sprintf("%s %s %s", e.Status, e.Ref[:min(7, len(e.Ref))], what))
			}
			if !maps.EqualFunc(got, want, slices.Equal) {
				for name := range want {
					if !slices.Equal(got[name], want[name]) {
						t.Errorf("%s:\n got %s\nwant %s", name, strings.Join(got[name], "\n     "), strings.Join(want[name], "\n     "))
					}
				}
			}
		})
	}
}

const release, timeout = "HelmRelease/apps/api", "Helm upgrade failed for release apps/api with chart api@1.0.0: timeout"

func applies(after time.Duration, sha string) say {
	return say{after, "Kustomization/flux-system/apps", sha, "Progressing", "HelmRelease/apps/api configured"}
}

// releases is what the ledger has about HelmReleases.
func (s *fluxStory) releases() []string {
	return slices.DeleteFunc(s.ledger(), func(e string) bool { return strings.Contains(e, " Kustomization ") })
}

// One message is enough for one broken deploy.
func TestRetriesDontNotifyAgain(t *testing.T) {
	s := newFluxStory(t, 10*time.Minute)
	var mu sync.Mutex
	var sent []string
	s.st.SetNotifyFunc(func(e model.Event, _ bool) {
		mu.Lock()
		defer mu.Unlock()
		if e.Status == model.StatusFailed {
			sent = append(sent, e.Ref[:1]+" "+e.Title)
		}
	})
	s.post(applies(0, "a"), say{time.Second, release, "1.0.0", "InstallSucceeded", ""}, applies(time.Minute, "b"))
	for i := range 5 {
		s.post(say{time.Duration(2+i) * time.Minute, release, "1.0.0", "UpgradeFailed", timeout})
	}
	s.post(applies(8*time.Minute, "c"), say{9 * time.Minute, release, "1.0.0", "UpgradeFailed", timeout})
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"b HelmRelease apps/api: UpgradeFailed", "c HelmRelease apps/api: UpgradeFailed"}; !slices.Equal(sent, want) {
		t.Errorf("got %q, want %q", sent, want)
	}
}

// A second broken version can fail before its commit is known. It must not pass for a
// retry of the first.
func TestTheNextFailureIsReportedFirst(t *testing.T) {
	started := []say{
		applies(0, "a"), {time.Second, release, "1.0.0", "InstallSucceeded", ""},
		applies(time.Minute, "b"), {2 * time.Minute, release, "1.0.0", "UpgradeFailed", timeout},
	}
	const other = "Helm upgrade failed for release apps/api with chart api@1.0.0: cannot patch"
	failure := func(after time.Duration, message string) say {
		return say{after, release, "1.0.0", "UpgradeFailed", message}
	}
	const at = 10 * time.Minute
	for name, tt := range map[string]struct {
		then []say
		want []string // after the install
		why  string   // of the latest failure
	}{
		"it is one of its own": {
			[]say{failure(at-time.Second, other), applies(at, "c")},
			[]string{"failed b HelmRelease apps/api: UpgradeFailed", "failed c HelmRelease apps/api: UpgradeFailed"}, other,
		},
		"for the same reason": {
			[]say{failure(at-time.Second, timeout), applies(at, "c")},
			[]string{"failed b HelmRelease apps/api: UpgradeFailed", "failed c HelmRelease apps/api: UpgradeFailed"}, timeout,
		},
		"and is retried": {
			[]say{failure(at-time.Second, other), applies(at, "c"), failure(at+time.Minute, other), failure(at+2*time.Minute, other)},
			[]string{"failed b HelmRelease apps/api: UpgradeFailed", "failed c HelmRelease apps/api: UpgradeFailed, 3 times"}, other,
		},
		"and repaired": {
			[]say{failure(at-time.Second, other), applies(at, "c"), applies(at+time.Minute, "d"), {at + 2*time.Minute, release, "1.0.0", "UpgradeSucceeded", ""}},
			[]string{"failed b HelmRelease apps/api: UpgradeFailed", "failed c HelmRelease apps/api: UpgradeFailed", "succeeded d HelmRelease apps/api: UpgradeSucceeded"}, "",
		},
		"it was a retry": {
			[]say{failure(at-time.Minute, timeout), applies(at, "c")},
			[]string{"failed b HelmRelease apps/api: UpgradeFailed, 2 times"}, timeout,
		},
		"it is retried all the time": {
			[]say{failure(at-2*time.Minute, timeout), failure(at-time.Second, timeout), applies(at, "c"), failure(at+time.Minute, timeout)},
			[]string{"failed b HelmRelease apps/api: UpgradeFailed, 3 times", "failed c HelmRelease apps/api: UpgradeFailed"}, timeout,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newFluxStory(t, 10*time.Minute)
			s.post(started...)
			s.post(tt.then...)
			if got := s.releases()[1:]; !slices.Equal(got, tt.want) {
				t.Errorf("\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(tt.want, "\n     "))
			}
			latest, _, err := s.st.ListEvents(t.Context(), store.Filter{Kinds: []string{"deploy"}, Limit: 1})
			if err != nil || !strings.Contains(latest[0].Payload, `"message":"`+tt.why+`"`) {
				t.Errorf("want %q in %+v, %v", tt.why, latest, err)
			}
		})
	}
}

// A Kustomization that waits for its release fails with it. That is no other deploy, also
// while the release is rolled back between two attempts.
func TestAKustomizationFailsWithItsRelease(t *testing.T) {
	s := newFluxStory(t, 10*time.Minute)
	s.post(
		applies(0, "a"), say{time.Second, release, "1.0.0", "InstallSucceeded", ""}, say{2 * time.Second, "Kustomization/flux-system/apps", "a", fine, finished},
		applies(time.Minute, "b"),
		say{2 * time.Minute, release, "1.0.0", "UpgradeFailed", timeout}, say{121 * time.Second, release, "1.0.0", "RollbackSucceeded", ""},
		say{3 * time.Minute, release, "1.0.0", "UpgradeFailed", timeout}, say{181 * time.Second, release, "1.0.0", "RollbackSucceeded", ""},
		say{4 * time.Minute, "Kustomization/flux-system/apps", "b", "HealthCheckFailed", "health check failed after 3m0s: timeout waiting for: [HelmRelease/apps/api status: 'InProgress']"},
	)
	want := []string{
		"succeeded a HelmRelease apps/api: InstallSucceeded",
		"failed b HelmRelease apps/api: UpgradeFailed, 2 times",
		"succeeded a HelmRelease apps/api: RollbackSucceeded, 2 times",
	}
	if got := s.ledger(); !slices.Equal(got, want) {
		t.Errorf("\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

// The same for one that applies another Kustomization.
func TestAKustomizationFailsWithAnother(t *testing.T) {
	const parent, child = "Kustomization/flux-system/all", "Kustomization/shop/api"
	s := newFluxStory(t, 10*time.Minute)
	s.post(
		say{0, child, "a", fine, finished}, say{0, parent, "a", fine, finished},
		say{time.Minute, parent, "b", "Progressing", "Kustomization/shop/api configured"},
		say{time.Minute, child, "b", "Progressing", changedApi},
		say{2 * time.Minute, child, "b", "HealthCheckFailed", "health check failed after 1m0s: timeout waiting for: [Deployment/shop/api status: 'InProgress']"},
		say{3 * time.Minute, parent, "b", "HealthCheckFailed", "health check failed after 2m0s: timeout waiting for: [Kustomization/shop/api status: 'InProgress']"},
	)
	want := []string{
		"succeeded a Kustomization shop/api: already running", "succeeded a Kustomization flux-system/all: already running",
		"failed b Kustomization shop/api: HealthCheckFailed",
	}
	if got := s.ledger(); !slices.Equal(got, want) {
		t.Errorf("\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

// A release can be annotated with the commit, for which no Kustomization is needed.
func TestRetriesOfAnAnnotatedRelease(t *testing.T) {
	ts, st := newFluxTestServer(t, 10*time.Minute)
	for i, commit := range []string{commitA, commitA, commitB} {
		var m map[string]any
		if err := json.Unmarshal(fluxFixture(t, "helmrelease_upgrade_failed.json"), &m); err != nil {
			t.Fatal(err)
		}
		m["timestamp"] = time.Now().Add(time.Duration(i-10) * time.Minute).UTC().Format(time.RFC3339)
		m["metadata"].(map[string]any)["commit"] = commit
		body, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if resp, rbody := postFlux(t, ts.URL, body, fluxSign(body)); (resp.StatusCode == http.StatusOK) != (i == 1) {
			t.Errorf("%d: %d %s", i, resp.StatusCode, rbody)
		}
	}
	if got := refs(t, st); !slices.Equal(got, []string{commitA, commitB}) {
		t.Errorf("got %q", got)
	}
}
