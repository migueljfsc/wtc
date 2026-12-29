package store

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestLatestWithoutRemoved(t *testing.T) {
	s := openTestStore(t)
	t.Helper()
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	of := func(kind, namespace, name string) func(*model.Event) {
		return func(e *model.Event) {
			e.Namespace = namespace
			if name != "" {
				e.Facts = fmt.Sprintf(`{"facts":{"object_kind":%q,"object_name":%q,"namespace":%q}}`, kind, name, namespace)
			}
		}
	}
	on := func(cluster string) func(*model.Event) { return func(e *model.Event) { e.Cluster = cluster } }
	n := 0
	add := func(k model.Kind, hour int, svc, version string, mods ...func(*model.Event)) {
		t.Helper()
		n++
		mods = append([]func(*model.Event){kind(k), status(model.StatusSucceeded), env("prod"), service(svc), artifact(version)}, mods...)
		if _, _, err := s.Ingest(t.Context(), testEvent(fmt.Sprintf("gone:%d", n), base.Add(time.Duration(hour)*time.Hour), mods...)); err != nil {
			t.Fatal(err)
		}
	}
	const deploy, removal = model.KindDeploy, model.KindRemoval

	add(deploy, 1, "stays", "v1")
	add(deploy, 1, "gone", "v1", of("HelmRelease", "apps", "gone"))
	add(removal, 2, "gone", "v1", of("HelmRelease", "apps", "gone"))
	add(deploy, 1, "back", "v1", of("HelmRelease", "apps", "back"))
	add(removal, 2, "back", "v1", of("HelmRelease", "apps", "back"))
	add(deploy, 3, "back", "v2", of("HelmRelease", "apps", "back"))
	add(deploy, 1, "failed", "v1", of("HelmRelease", "apps", "failed"))
	add(removal, 2, "failed", "v1", of("HelmRelease", "apps", "failed"), status(model.StatusFailed))
	// Several objects of one service.
	add(deploy, 1, "api", "v1", of("HelmRelease", "apps", "api"))
	add(deploy, 2, "api", "cache-v7", of("HelmRelease", "apps", "api-cache"))
	add(deploy, 3, "api", "cache-v8", of("HelmRelease", "apps", "api-cache"))
	add(removal, 4, "api", "cache-v8", of("HelmRelease", "apps", "api-cache"))
	// In one of two clusters.
	add(deploy, 1, "web", "v1", on("eu"), of("HelmRelease", "apps", "web"))
	add(deploy, 2, "web", "v2", on("us"), of("HelmRelease", "apps", "web"))
	add(removal, 3, "web", "v2", on("us"), of("HelmRelease", "apps", "web"))
	// Whoever reports no object means all of the service, or what is in the namespace.
	add(deploy, 1, "hand", "v1", on("eu"), of("HelmRelease", "apps", "hand"))
	add(removal, 2, "hand", "")
	add(deploy, 1, "spaces", "v1", of("", "one", ""))
	add(deploy, 2, "spaces", "v2", of("", "two", ""))
	add(removal, 3, "spaces", "", of("", "two", ""))
	// Flux's objects can be in another namespace than what they deploy.
	add(deploy, 1, "hotfix", "v1", on("eu"), of("HelmRelease", "flux-system", "hotfix"))
	add(deploy, 2, "hotfix", "v2", of("", "shop", ""))
	add(removal, 3, "hotfix", "", on("eu"), of("HelmRelease", "flux-system", "hotfix"))
	add(deploy, 1, "helm", "v1", on("eu"), of("HelmRelease", "flux-system", "helm"))
	add(removal, 2, "helm", "", of("", "shop", ""))
	// What the deploy doesn't say can't tell them apart.
	add(deploy, 1, "vague", "v1")
	add(removal, 2, "vague", "v1", on("eu"), of("HelmRelease", "apps", "vague"))
	// Facts that can't be read are as good as none.
	add(deploy, 1, "damaged", "v1", func(e *model.Event) { e.Facts = `{"facts":{"object_kind":"Helm` })
	add(removal, 2, "damaged", "v1", of("HelmRelease", "apps", "damaged"))
	// In another environment.
	add(deploy, 1, "stays", "v1", env("dev"))
	add(removal, 2, "stays", "v1", env("dev"))

	check := func(what string, latest func() ([]model.Event, error), want ...string) {
		t.Helper()
		events, err := latest()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.IsSortedFunc(events, func(a, b model.Event) int { return b.TS.Compare(a.TS) }) {
			t.Errorf("%s: not the newest first", what)
		}
		var got []string
		for _, e := range events {
			got = append(got, e.Env+"/"+e.Service+" "+e.Artifact)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s:\ngot  %q\nwant %q", what, got, want)
		}
	}
	both := []string{"prod", "dev"}
	check("now", func() ([]model.Event, error) {
		return s.LatestSucceededDeploys(t.Context(), both, time.Time{}, AggScope{})
	}, "prod/api v1", "prod/back v2", "prod/failed v1", "prod/spaces v1", "prod/stays v1", "prod/web v1")
	check("per cluster", func() ([]model.Event, error) {
		return s.LatestSucceededPerCluster(t.Context(), both, time.Time{}, AggScope{})
	}, "prod/api v1", "prod/back v2", "prod/failed v1", "prod/spaces v1", "prod/stays v1", "prod/web v1")
	check("before the removals", func() ([]model.Event, error) {
		return s.LatestSucceededPerCluster(t.Context(), both, base.Add(90*time.Minute), AggScope{})
	}, "dev/stays v1", "prod/api v1", "prod/back v1", "prod/damaged v1", "prod/failed v1", "prod/gone v1", "prod/hand v1", "prod/helm v1", "prod/hotfix v1", "prod/spaces v1", "prod/stays v1", "prod/vague v1", "prod/web v1")
	check("of one service", func() ([]model.Event, error) {
		return s.LatestSucceededDeploys(t.Context(), both, time.Time{}, AggScope{Services: []string{"api"}})
	}, "prod/api v1")
}

// Ledgers from before have uninstalls as deploys.
func TestMigrationOfUninstalls(t *testing.T) {
	s := openTestStore(t)
	const object = "flux:staging:HelmRelease/apps/api:2.0.0:"
	for key, k := range map[string]model.Kind{
		object + "InstallSucceeded:2026-06-01T00:00:00Z":             model.KindDeploy,
		object + "UninstallSucceeded:2026-06-02T00:00:00Z":           model.KindDeploy,
		object + "UninstallFailed:2026-06-03T00:00:00Z":              model.KindDeploy,
		"flux:staging:HelmRelease/apps/old:2.0.0:UninstallSucceeded": model.KindDeploy, // no time in the key
		"mine:UninstallSucceeded:1":                                  model.KindDeploy,
	} {
		e := testEvent(key, time.Now(), kind(k))
		if key[:4] == "flux" {
			e.Source = model.SourceFlux
		}
		if _, _, err := s.Ingest(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"migrations/sqlite/0010_removals.sql", "migrations/postgres/0010_removals.sql"} {
		if _, err := s.writeDB.Exec(`UPDATE events SET kind = 'deploy'`); err != nil {
			t.Fatal(err)
		}
		migration, err := migrationsFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.writeDB.Exec(string(migration)); err != nil {
			t.Fatal(err)
		}
		events, _, err := s.ListEvents(t.Context(), Filter{Kinds: []string{"removal"}})
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 3 {
			t.Errorf("%s: %d removals, want 3: %+v", name, len(events), events)
		}
	}
}
