package flux

import (
	"slices"
	"testing"
	"time"
)

func TestScheduleOf(t *testing.T) {
	for name, want := range map[string]*Schedule{
		"kustomization_reconcile_succeeded.json":  {Cluster: "dev", Object: "Kustomization/flux-system/podinfo", Every: time.Minute},
		"kustomization_health_failed.json":        {Cluster: "hera", Object: "Kustomization/hera/infra-cert"},
		"kustomization_waits_for_dependency.json": {Cluster: "prod", Object: "Kustomization/flux-system/waits"},
		"kustomization_changed_deployment.json":   {Cluster: "hera", Object: "Kustomization/hera/infra-cert"},
		"kustomization_finalized.json":            {Cluster: "staging", Object: "Kustomization/flux-system/web", Ended: true},
		"kustomization_finalized_echo.json":       {Cluster: "staging", Object: "Kustomization/flux-system/web", Every: time.Minute},
		"helmrelease_upgrade_v9.json":             nil, // silent unless it does something
		"gitrepository_new_artifact.json":         nil,
		"image_automation_up_to_date.json":        nil,
	} {
		got := ScheduleOf(loadEvent(t, name))
		if got == nil || want == nil {
			if (got == nil) != (want == nil) {
				t.Errorf("%s: got %+v, want %+v", name, got, want)
			}
			continue
		}
		if got.Cluster != want.Cluster || got.Object != want.Object || got.Every != want.Every || got.Ended != want.Ended || len(got.Deleted) != 0 {
			t.Errorf("%s: got %+v, want %+v", name, got, want)
		}
	}
}

func TestScheduleOfAnotherDeleted(t *testing.T) {
	fe := loadEvent(t, "kustomization_changed_deployment.json")
	fe.Message = "Kustomization/shop/api deleted\nKustomization/shop/web configured\nHelmRelease/shop/db deleted"
	if got := ScheduleOf(fe).Deleted; !slices.Equal(got, []string{"Kustomization/shop/api"}) {
		t.Errorf("deleted: %q", got)
	}
}

func TestScheduleKnowsWhatWasDeleted(t *testing.T) {
	_, _, report := Normalize(loadEvent(t, "kustomization_finalized.json"), time.Now())
	if got := ScheduleOf(loadEvent(t, "kustomization_finalized_echo.json")).Gone; got == "" || got != report.Gone {
		t.Errorf("got %q, want %q", got, report.Gone)
	}
}
