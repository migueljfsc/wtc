package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

// restart is an outage of wtc that ends now.
func (s *fluxStory) restart() {
	s.t.Helper()
	time.Sleep(2 * time.Millisecond) // the ledger tells no less apart
	s.url = startFluxTestServer(s.t, s.st, s.window).URL
}

// heard makes the Kustomization's last word arrive that long from now.
func (s *fluxStory) heard(from time.Duration) {
	s.t.Helper()
	if err := s.st.ForgetReconciler(s.t.Context(), "dev", kust); err != nil {
		s.t.Fatal(err)
	}
	if _, err := s.st.NoteReconciler(s.t.Context(), "dev", kust, 10*time.Minute, time.Now().Add(from)); err != nil {
		s.t.Fatal(err)
	}
}

// commit is what the code host tells of one. Its parent is the letter before it, and it sets
// an image tag wherever it goes.
func (s *fluxStory) commit(after time.Duration, sha string, places ...model.Place) {
	s.t.Helper()
	parent := string(sha[0] - 1)
	e := model.Event{
		ID: model.NewID(), TS: s.start.Add(after), IngestedAt: time.Now(), Source: model.SourceGitHub, Kind: model.KindPush, Status: model.StatusSucceeded,
		Repo: "acme/api", Ref: strings.Repeat(sha, 40), Title: "change " + sha, DedupKey: "github:push:" + sha,
		Payload: fmt.Sprintf(`{"image_bumps":[{"file":"api.yaml","old":"1.%s.0","new":"1.%s.0"}]}`, number(parent), number(sha)),
		Facts:   normalize.EncodeFactsRecord(normalize.Facts{Source: "github", Event: "push", Parents: []string{strings.Repeat(parent, 40)}}, nil),
	}
	if len(places) > 0 {
		e.Env, e.Service, e.Cluster, e.Places = places[0].Env, places[0].Service, places[0].Cluster, places[1:]
	}
	if _, _, err := s.st.Ingest(s.t.Context(), &e); err != nil {
		s.t.Fatal(err)
	}
}

func number(sha string) string { return fmt.Sprint(int(sha[0] - '`')) }

// images are what runs in dev, as `wtc diff` has it.
func (s *fluxStory) images() string {
	s.t.Helper()
	tags, err := normalize.NewTagResolver(nil)
	if err != nil {
		s.t.Fatal(err)
	}
	m, err := query.VersionMatrix(s.t.Context(), s.st, tags, []string{"dev"}, time.Time{}, store.AggScope{}, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	var out []string
	for _, row := range m.Services {
		out = append(out, row.Service+" "+row.Cells["dev"].Tag)
	}
	return strings.Join(out, ", ")
}

// deployed compares the deploys, oldest first.
func (s *fluxStory) deployed(what string, want ...string) {
	s.t.Helper()
	if got := s.ledger("deploy", "rollback"); !slices.Equal(got, want) {
		s.t.Errorf("%s:\n got %s\nwant %s", what, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

var api, web = model.Place{Env: "dev", Service: "api"}, model.Place{Env: "dev", Service: "web"}

const (
	shopApi        = "HelmRelease/shop/api"
	upgraded       = "Helm upgrade succeeded for release shop/api.v2 with chart api@1.0.0"
	changedRelease = "HelmRelease/shop/api configured"
	missedDeploy   = "deployed while wtc wasn't listening"
)

// A deploy that Flux made during a restart is only seen from the next reconciles.
func TestADeployThatWasMissed(t *testing.T) {
	for _, window := range []time.Duration{0, 10 * time.Minute} {
		s := newFluxStory(t, window)
		s.commit(0, "a", api)
		s.post(
			say{time.Minute, kust, "a", "Progressing", changedApi},
			say{2 * time.Minute, kust, "a", fine, finished},
		)
		first := "succeeded a Kustomization shop/api: Deployment api configured"

		s.commit(10*time.Minute, "b", api)
		s.restart()
		s.post(say{20 * time.Minute, kust, "b", fine, finished})
		s.deployed("it may have been missed", first)
		s.post(say{30 * time.Minute, kust, "b", fine, finished})
		second := "succeeded b Kustomization shop/api: " + missedDeploy
		s.deployed("the next run", first, second)
		if got := s.images(); got != "api 1.2.0" {
			t.Errorf("runs %q", got)
		}
		s.post(say{40 * time.Minute, kust, "b", fine, finished})
		s.deployed("one after that", first, second)

		// Now wtc is there, and hears that nothing changes.
		s.commit(41*time.Minute, "c", api)
		s.post(say{42 * time.Minute, kust, "c", fine, finished}, say{52 * time.Minute, kust, "c", fine, finished})
		s.deployed("nothing changed", first, second)
		// Neither did a restart that missed nothing.
		s.restart()
		s.commit(53*time.Minute, "d", web)
		s.post(say{62 * time.Minute, kust, "d", fine, finished}, say{72 * time.Minute, kust, "d", fine, finished})
		s.deployed("nothing was missed", first, second)
	}

	// It was there before wtc, which has never heard what it applies.
	s := newFluxStory(t, 0)
	s.commit(0, "a", api)
	s.post(say{time.Minute, kust, "a", fine, finished})
	s.restart()
	s.commit(10*time.Minute, "b", api)
	s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished})
	s.deployed("there before", "succeeded a Kustomization shop/api: already running", "succeeded b Kustomization shop/api: "+missedDeploy)
}

// uneventful is a busy repo: many commits that change nothing where the Kustomization is.
func (s *fluxStory) uneventful(after time.Duration) {
	s.t.Helper()
	for i := range 2 * recentEntries {
		s.post(say{after + time.Duration(i)*time.Second, kust, fmt.Sprintf("%x", 0xa000+i), fine, finished})
	}
}

func TestADeployThatWasMissedAfterManyCommits(t *testing.T) {
	s := newFluxStory(t, 0)
	s.commit(0, "a", api)
	s.post(say{time.Minute, kust, "a", "Progressing", changedApi}, say{2 * time.Minute, kust, "a", fine, finished})
	s.uneventful(3 * time.Minute)
	s.commit(5*time.Minute, "b")
	s.post(say{6 * time.Minute, kust, "b", fine, finished})
	s.restart()
	s.commit(10*time.Minute, "c", api)
	s.post(say{20 * time.Minute, kust, "c", fine, finished}, say{30 * time.Minute, kust, "c", fine, finished})
	s.deployed("missed", "succeeded a Kustomization shop/api: Deployment api configured", "succeeded c Kustomization shop/api: "+missedDeploy)
}

func TestAReleaseThatWasMissed(t *testing.T) {
	setup := func(t *testing.T) *fluxStory {
		s := newFluxStory(t, 10*time.Minute)
		s.commit(0, "a", api)
		s.post(
			say{time.Minute, kust, "a", "Progressing", changedRelease},
			say{time.Minute + 20*time.Second, shopApi, "1.0.0", "UpgradeSucceeded", upgraded},
			say{2 * time.Minute, kust, "a", fine, finished},
		)
		return s
	}
	const (
		first  = "succeeded a HelmRelease shop/api: UpgradeSucceeded"
		missed = "succeeded b HelmRelease shop/api: " + missedDeploy
	)

	s := setup(t)
	s.restart()
	s.commit(10*time.Minute, "b", api)
	s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished}, say{40 * time.Minute, kust, "b", fine, finished})
	s.deployed("missed", first, missed)
	if got := s.images(); got != "api 1.2.0" {
		t.Errorf("runs %q", got)
	}
	events, _, err := s.st.ListEvents(t.Context(), store.Filter{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if e := events[0]; e.TS != s.start.Add(20*time.Minute).UTC() || e.Env != "dev" || e.Service != "api" || e.Cluster != "dev" || e.Namespace != "shop" || e.Actor != "flux" || e.Artifact != "" || e.Facts == "" {
		t.Errorf("%+v", e)
	}
	// What the release says next is about that commit.
	s.post(say{41 * time.Minute, shopApi, "1.0.0", "TestSucceeded", "Helm test succeeded"})
	s.deployed("a test", first, missed, "succeeded b HelmRelease shop/api: TestSucceeded")

	// The Kustomization was there before wtc, which goes by the release from then on.
	s = newFluxStory(t, 0)
	s.commit(0, "a", api)
	s.post(
		say{time.Minute, kust, "a", fine, finished},
		say{11 * time.Minute, kust, "a", "Progressing", changedRelease},
		say{12 * time.Minute, shopApi, "1.0.0", "UpgradeSucceeded", upgraded},
		say{13 * time.Minute, kust, "a", fine, finished},
	)
	before := s.ledger("deploy")
	s.restart()
	s.commit(14*time.Minute, "b", api)
	s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished})
	s.deployed("one entry, not two", append(before, missed)...)

	// It is upgraded while the Kustomization goes on.
	s = setup(t)
	s.restart()
	s.commit(10*time.Minute, "b", api)
	s.post(
		say{11 * time.Minute, kust, "b", "Progressing", changedRelease},
		say{11*time.Minute + 5*time.Second, kust, "b", fine, finished},
		say{12 * time.Minute, kust, "b", fine, finished},
	)
	s.deployed("not yet", first)
	s.post(say{14 * time.Minute, shopApi, "1.0.0", "UpgradeSucceeded", strings.Replace(upgraded, "v2", "v3", 1)}, say{20 * time.Minute, kust, "b", fine, finished})
	s.deployed("a slow upgrade", first, "succeeded b HelmRelease shop/api: UpgradeSucceeded")

	// Another commit changes it before anyone looked.
	s = setup(t)
	s.restart()
	s.commit(10*time.Minute, "b", api)
	s.commit(15*time.Minute, "c", web)
	s.post(
		say{20 * time.Minute, kust, "b", fine, finished},
		say{21 * time.Minute, kust, "c", "Progressing", "HelmRelease/shop/web configured"},
		say{22 * time.Minute, kust, "c", fine, finished},
	)
	s.deployed("too early", first)
	s.post(say{32 * time.Minute, kust, "c", fine, finished})
	s.deployed("later", first, "succeeded c HelmRelease shop/api: "+missedDeploy)

	// It is only the end that was missed.
	s = setup(t)
	s.commit(10*time.Minute, "b", api)
	s.post(say{11 * time.Minute, kust, "b", "Progressing", changedRelease})
	s.restart()
	s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished})
	s.deployed("only the end", first, missed)

	// Or what Helm said, after the Kustomization had finished without waiting for that.
	s = setup(t)
	s.commit(10*time.Minute, "b", api)
	s.post(
		say{11 * time.Minute, kust, "b", "Progressing", changedRelease},
		say{11*time.Minute + 2*time.Second, kust, "b", fine, finished},
	)
	s.restart()
	s.post(say{12 * time.Minute, kust, "b", fine, finished})
	s.deployed("Helm may still be at it", first)
	s.post(say{21 * time.Minute, kust, "b", fine, finished}, say{31 * time.Minute, kust, "b", fine, finished})
	s.deployed("only what Helm said", first, missed)

	// Or only the beginning. Then Helm's own message gets the right commit.
	s = setup(t)
	s.restart()
	s.commit(10*time.Minute, "b", api)
	s.post(
		say{11 * time.Minute, shopApi, "1.0.0", "UpgradeSucceeded", strings.Replace(upgraded, "v2", "v3", 1)},
		say{12 * time.Minute, kust, "b", fine, finished}, say{22 * time.Minute, kust, "b", fine, finished},
	)
	s.deployed("only the beginning", first, "succeeded b HelmRelease shop/api: UpgradeSucceeded")
	s.post(say{23 * time.Minute, shopApi, "1.0.0", "TestSucceeded", "Helm test succeeded"})
	s.deployed("and what it says next", first, "succeeded b HelmRelease shop/api: UpgradeSucceeded", "succeeded b HelmRelease shop/api: TestSucceeded")

	// It happens again.
	s = setup(t)
	for i, sha := range []string{"b", "c"} {
		s.restart()
		at := time.Duration(1+i) * 10 * time.Minute
		s.commit(at, sha, api)
		s.post(say{at + time.Minute, kust, sha, fine, finished}, say{at + 7*time.Minute, kust, sha, fine, finished})
	}
	s.deployed("twice", first, missed, strings.Replace(missed, " b ", " c ", 1))

	// The upgrade from before was slower than the next merge.
	s = newFluxStory(t, 0)
	s.commit(0, "a", api)
	s.commit(2*time.Minute, "b", api)
	s.post(
		say{time.Minute, kust, "a", "Progressing", changedRelease},
		say{3 * time.Minute, shopApi, "1.0.0", "UpgradeSucceeded", upgraded},
		say{3*time.Minute + time.Second, kust, "a", fine, finished},
	)
	s.restart()
	s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished})
	s.deployed("a slow one before", first, missed)

	// Somebody changed the cluster before it went away.
	s = setup(t)
	s.post(say{5 * time.Minute, shopApi, "1.0.0", "DriftDetected", "Cluster state of release shop/api.v2 has drifted from the desired state:\nDeployment/shop/api changed (0 additions, 1 changes, 0 removals)"})
	if got := s.ledger("manual"); len(got) != 1 {
		t.Fatalf("drift: %q", got)
	}
	s.restart()
	s.commit(10*time.Minute, "b", api)
	s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished})
	s.deployed("after drift", first, missed)

	// A deploy that Helm rolled back, and the one that works.
	s = setup(t)
	s.post(say{5 * time.Minute, shopApi, "1.0.0", "RollbackSucceeded", "Helm rollback to previous release shop/api.v2 with chart api@1.0.0 succeeded"})
	before = s.ledger("deploy", "rollback")
	if len(before) != 2 {
		t.Fatalf("rollback: %q", before)
	}
	s.restart()
	s.commit(10*time.Minute, "b", api)
	s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished})
	s.deployed("after a rollback", append(before, missed)...)
	if n := len(s.ledger("rollback")); n != 1 {
		t.Errorf("%d rollbacks", n)
	}

	// The Kustomization waited for it in vain, and says that it works after all.
	s = setup(t)
	s.commit(10*time.Minute, "b", api)
	s.post(
		say{11 * time.Minute, kust, "b", "Progressing", changedRelease},
		say{16 * time.Minute, kust, "b", "HealthCheckFailed", "health check failed after 5m0s: timeout waiting for: [HelmRelease/shop/api status: 'InProgress']"},
	)
	s.heard(10 * time.Minute) // it has failed for a while
	s.restart()
	s.post(say{18 * time.Minute, kust, "b", fine, finished})
	if got := s.ledger("deploy"); slices.Contains(got, missed) {
		t.Errorf("a failed check, too early: %q", got)
	}
	s.post(say{28 * time.Minute, kust, "b", fine, finished})
	if got := s.ledger("deploy"); !slices.Contains(got, missed) {
		t.Errorf("a failed check: %q", got)
	}
	// That was no deploy of its own, so the next one isn't, either.
	s.restart()
	s.commit(30*time.Minute, "c", api)
	before = s.ledger("deploy", "rollback")
	s.post(say{40 * time.Minute, kust, "c", fine, finished}, say{50 * time.Minute, kust, "c", fine, finished})
	s.deployed("the one after", append(before, strings.Replace(missed, " b ", " c ", 1))...)
}

// The first that wtc hears can be a failure, which doesn't always name a commit.
func TestMissedBeforeAFailure(t *testing.T) {
	const missed = "succeeded b HelmRelease shop/api: " + missedDeploy
	for name, failure := range map[string]say{
		"no commit": {20 * time.Minute, kust, "", "ArtifactFailed", "Source artifact not found, retrying in 30s"},
		"a commit":  {20 * time.Minute, kust, "b", "HealthCheckFailed", "health check failed after 5m0s: timeout waiting for: [HelmRelease/shop/api status: 'InProgress']"},
	} {
		s := newFluxStory(t, 0)
		s.commit(0, "a", api)
		s.post(
			say{time.Minute, kust, "a", "Progressing", changedRelease},
			say{time.Minute + 20*time.Second, shopApi, "1.0.0", "UpgradeSucceeded", upgraded},
			say{2 * time.Minute, kust, "a", fine, finished},
		)
		s.restart()
		s.commit(10*time.Minute, "b", api)
		s.post(failure, say{29 * time.Minute, kust, "b", fine, finished})
		if got := s.ledger("deploy"); slices.Contains(got, missed) {
			t.Errorf("%s, too early: %q", name, got)
		}
		s.post(say{39 * time.Minute, kust, "b", fine, finished})
		if got := s.ledger("deploy"); !slices.Contains(got, missed) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// A Kustomization can deploy by itself and apply releases, too.
func TestMissedWithReleasesBeside(t *testing.T) {
	const redis = "HelmRelease/shop/redis"
	setup := func() *fluxStory {
		s := newFluxStory(t, 0)
		s.commit(0, "a", api)
		s.post(
			say{time.Minute, kust, "a", "Progressing", changedApi + "\n" + redis + " created"},
			say{2 * time.Minute, redis, "1.0.0", "InstallSucceeded", "Helm install succeeded for release shop/redis.v1 with chart redis@1.0.0"},
			say{3 * time.Minute, kust, "a", fine, finished},
		)
		return s
	}
	s := setup()
	before := s.ledger("deploy")
	s.restart()
	s.commit(10*time.Minute, "b", api)
	s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished})
	s.deployed("its own", append(before, "succeeded b Kustomization shop/api: "+missedDeploy)...)

	// It said that only the release changed.
	s = setup()
	s.commit(10*time.Minute, "b", api)
	s.post(say{11 * time.Minute, kust, "b", "Progressing", redis + " configured"})
	s.restart()
	s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished})
	s.deployed("not its own", before...)
}

// Commits are often named after the repo, as the Kustomization is, and not after the release.
func TestAMissedReleaseWithAnotherName(t *testing.T) {
	const (
		web       = "HelmRelease/shop/web"
		configure = web + " configured"
	)
	var (
		upgrade = say{3 * time.Minute, web, "1.0.0", "UpgradeSucceeded", "Helm upgrade succeeded for release shop/web.v2 with chart web@1.0.0"}
		end     = say{4 * time.Minute, kust, "a", fine, finished}
	)
	for name, c := range map[string]struct {
		before []say
		found  bool
	}{
		"it waits":             {[]say{{2 * time.Minute, kust, "a", "Progressing", configure}, upgrade, end}, true},
		"it doesn't wait":      {[]say{{2 * time.Minute, kust, "a", "Progressing", configure}, {2*time.Minute + time.Second, kust, "a", fine, finished}, upgrade}, true},
		"it was there before":  {[]say{{time.Minute, kust, "a", fine, finished}, {2 * time.Minute, kust, "a", "Progressing", configure}, upgrade, end}, true},
		"it applies two":       {[]say{{2 * time.Minute, kust, "a", "Progressing", configure + "\nHelmRelease/shop/docs configured"}, upgrade, end}, false}, // which one isn't known
		"it deploys by itself": {[]say{{2 * time.Minute, kust, "a", "Progressing", configure + "\n" + changedApi}, upgrade, end}, false},
	} {
		s := newFluxStory(t, 0)
		s.commit(0, "a", api)
		s.post(c.before...)
		want := s.ledger("deploy")
		s.restart()
		s.commit(10*time.Minute, "b", api)
		s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished})
		if c.found {
			want = append(want, "succeeded b HelmRelease shop/web: "+missedDeploy)
		} else if strings.Contains(name, "itself") {
			want = append(want, "succeeded b Kustomization shop/api: "+missedDeploy)
		}
		s.deployed(name, want...)
	}
}

func TestNothingWasMissed(t *testing.T) {
	const first = "succeeded a HelmRelease shop/api: UpgradeSucceeded"
	for name, tell := range map[string]func(s *fluxStory){
		"a commit about something else": func(s *fluxStory) {
			s.restart()
			s.commit(10*time.Minute, "b", web, model.Place{Env: "prod", Service: "api"}, model.Place{Env: "dev", Service: "api", Cluster: "other"}, model.Place{Env: "dev"})
		},
		"wtc was there": func(s *fluxStory) {
			s.commit(10*time.Minute, "b", api)
		},
		"wtc was there when it was applied": func(s *fluxStory) {
			s.commit(10*time.Minute, "b", api)
			s.post(say{11 * time.Minute, kust, "b", fine, finished}) // it is suspended, perhaps
			s.restart()
			s.commit(12*time.Minute, "c")
			s.post(say{13 * time.Minute, kust, "c", fine, finished}, say{23 * time.Minute, kust, "c", fine, finished})
			s.commit(24*time.Minute, "d")
			s.post(say{25 * time.Minute, kust, "d", fine, finished}, say{35 * time.Minute, kust, "d", fine, finished})
		},
		"nobody has told of the commit": func(s *fluxStory) {
			s.restart()
		},
		"it was put back": func(s *fluxStory) {
			s.restart()
			s.commit(10*time.Minute, "b", api)
			s.post(say{11 * time.Minute, shopApi, "1.0.0", "RollbackSucceeded", "Helm rollback to previous release shop/api.v2 with chart api@1.0.0 succeeded"})
		},
		"it is uninstalled": func(s *fluxStory) {
			s.post(say{5 * time.Minute, shopApi, "1.0.0", "UninstallSucceeded", "Helm uninstall succeeded for release shop/api.v2 with chart api@1.0.0"})
			s.restart()
			s.commit(10*time.Minute, "b", api)
		},
		"it fails": func(s *fluxStory) {
			s.post(say{5 * time.Minute, shopApi, "1.0.0", "UpgradeFailed", "Helm upgrade failed for release shop/api with chart api@1.0.0: timeout"})
			s.restart()
			s.commit(10*time.Minute, "b", api)
		},
		"Helm had nothing to do": func(s *fluxStory) {
			s.commit(10*time.Minute, "b", api)
			s.post(say{11 * time.Minute, kust, "b", "Progressing", changedRelease}, say{12 * time.Minute, kust, "b", fine, finished})
			s.heard(6 * time.Minute) // wtc would have been told by then
			s.restart()
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newFluxStory(t, 0)
			s.commit(0, "a", api)
			s.post(
				say{time.Minute, kust, "a", "Progressing", changedRelease},
				say{time.Minute + 20*time.Second, shopApi, "1.0.0", "UpgradeSucceeded", upgraded},
				say{2 * time.Minute, kust, "a", fine, finished},
			)
			tell(s)
			s.post(say{40 * time.Minute, kust, "b", fine, finished}, say{50 * time.Minute, kust, "b", fine, finished})
			if got := s.ledger("deploy", "rollback"); !slices.Equal(got[:1], []string{first}) || slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, missedDeploy) || strings.Contains(l, " b ") }) {
				t.Errorf("%q", got)
			}
		})
	}
}

// The code host can be asked later than Flux tells, and wtc can restart again meanwhile.
func TestMissedDeploysCanWait(t *testing.T) {
	s := newFluxStory(t, 10*time.Minute)
	s.commit(0, "a", api)
	s.post(say{time.Minute, kust, "a", "Progressing", changedApi}, say{2 * time.Minute, kust, "a", fine, finished})
	s.restart()
	s.post(say{20 * time.Minute, kust, "b", fine, finished}, say{30 * time.Minute, kust, "b", fine, finished})
	s.restart()
	s.post(say{40 * time.Minute, kust, "b", fine, finished})
	first := "succeeded a Kustomization shop/api: Deployment api configured"
	s.deployed("nobody has told of the commit", first)
	s.post(say{45 * time.Minute, kust, "b", fine, finished})
	s.commit(10*time.Minute, "b", api)
	s.post(say{50 * time.Minute, kust, "b", fine, finished})
	s.deployed("now somebody has", first, "succeeded b Kustomization shop/api: "+missedDeploy)

	// It fails first, which Flux goes on saying.
	s.restart()
	s.commit(55*time.Minute, "c", api)
	health := "health check failed after 1m0s: timeout waiting for: [Deployment/shop/api status: 'InProgress']"
	s.post(say{60 * time.Minute, kust, "c", "HealthCheckFailed", health}, say{62 * time.Minute, kust, "c", "HealthCheckFailed", health})
	failed := []string{first, "succeeded b Kustomization shop/api: " + missedDeploy, "failed c Kustomization shop/api: HealthCheckFailed"}
	s.deployed("a failure", failed...)
	s.post(say{70 * time.Minute, kust, "c", fine, finished}, say{80 * time.Minute, kust, "c", fine, finished})
	s.deployed("that ended", append(failed, "succeeded c Kustomization shop/api: recovered")...)
}

// A broken network has the same effect as a restart.
func TestMissedWhileFluxCouldNotReachWtc(t *testing.T) {
	s := newFluxStory(t, 0)
	s.commit(0, "a", api)
	s.post(say{time.Minute, kust, "a", "Progressing", changedApi}, say{2 * time.Minute, kust, "a", fine, finished})
	s.commit(10*time.Minute, "b", api)
	s.heard(-time.Hour)
	s.post(say{70 * time.Minute, kust, "b", fine, finished}, say{80 * time.Minute, kust, "b", fine, finished})
	s.deployed("an hour of silence", "succeeded a Kustomization shop/api: Deployment api configured", "succeeded b Kustomization shop/api: "+missedDeploy)
	if n := len(slices.DeleteFunc(s.ledger("reconcile"), func(l string) bool { return !strings.Contains(l, "nothing changed") })); n != 0 {
		t.Errorf("%d say that nothing changed", n)
	}

	// The last that arrived was a deploy, which keeps its commit.
	s = newFluxStory(t, 0)
	s.commit(0, "a", api)
	s.post(
		say{time.Minute, kust, "a", "Progressing", changedRelease},
		say{time.Minute + 2*time.Second, kust, "a", fine, finished},
		say{2 * time.Minute, shopApi, "1.0.0", "UpgradeSucceeded", upgraded},
	)
	s.heard(-time.Hour)
	s.commit(10*time.Minute, "b", api)
	s.post(say{70 * time.Minute, kust, "b", fine, finished}, say{80 * time.Minute, kust, "b", fine, finished})
	s.deployed("a release", "succeeded a Kustomization shop/api: HelmRelease api configured", "succeeded a HelmRelease shop/api: UpgradeSucceeded", "succeeded b HelmRelease shop/api: "+missedDeploy)
}
