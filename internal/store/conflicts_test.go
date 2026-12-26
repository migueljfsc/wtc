package store

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestConflicts(t *testing.T)   { testConflicts(t, openTestStore(t)) }
func TestPGConflicts(t *testing.T) { testConflicts(t, openTestPG(t)) }

func testConflicts(t *testing.T, s *Store) {
	now := time.Now().UTC().Truncate(time.Second)
	for i, e := range []struct {
		env, service, object, namespace string
		kind                            model.Kind
	}{
		{"dev", "web", "HelmRelease", "shop", model.KindDeploy},
		{"dev", "web", "HelmRelease", "feat-1", model.KindDeploy},
		{"dev", "web", "HelmRelease", "feat-2", model.KindDeploy},
		{"dev", "web", "HelmRelease", "feat-1", model.KindRemoval},
		// A Kustomization that applies the release of the same name.
		{"dev", "api", "Kustomization", "flux-system", model.KindDeploy},
		{"dev", "api", "HelmRelease", "shop", model.KindDeploy},
		// Only one is left.
		{"dev", "docs", "HelmRelease", "shop", model.KindDeploy},
		{"dev", "docs", "HelmRelease", "feat-1", model.KindDeploy},
		{"dev", "docs", "HelmRelease", "feat-1", model.KindRemoval},
		// Each has an environment of its own.
		{"pr-1", "cart", "HelmRelease", "feat-1", model.KindDeploy},
		{"pr-2", "cart", "HelmRelease", "feat-2", model.KindDeploy},
	} {
		ev := testEvent(filterKey("conflict", i), now.Add(time.Duration(i-60)*time.Minute), func(ev *model.Event) {
			ev.Source, ev.Kind, ev.Env, ev.Cluster, ev.Service, ev.Namespace = model.SourceFlux, e.kind, e.env, "dev", e.service, e.namespace
			ev.Title = fmt.Sprintf("%s %s/%s: Done", e.object, e.namespace, e.service)
		})
		if _, _, err := s.Ingest(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Conflicts(t.Context(), now.Add(-2*time.Hour))
	want := []Conflict{{Env: "dev", Cluster: "dev", Service: "web", Objects: []string{"HelmRelease feat-2/web", "HelmRelease shop/web"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
	if got, err := s.Conflicts(t.Context(), now); err != nil || len(got) != 0 {
		t.Errorf("before the window: %+v, %v", got, err)
	}
}
