package flux

import (
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestRemovals(t *testing.T) {
	for name, want := range map[string]struct {
		title, artifact, ref string
	}{
		"helmrelease_uninstall.json":             {"HelmRelease apps/fast: UninstallSucceeded", "fast@1.0.0", ""},
		"helmrelease_uninstall_remediation.json": {"HelmRelease apps/broken: UninstallSucceeded", "broken@2.0.0", ""},
		"kustomization_finalized.json":           {"Kustomization flux-system/web: Deleted", "", "68f1c124e19d1813e605d001657d19af74979d9d"},
	} {
		ev, _, _ := Normalize(loadEvent(t, name), testNow)
		if ev == nil || ev.Validate() != nil {
			t.Fatalf("%s: %+v", name, ev)
		}
		if ev.Kind != model.KindRemoval || ev.Status != model.StatusSucceeded || ev.Title != want.title || ev.Artifact != want.artifact || ev.Ref != want.ref {
			t.Errorf("%s: %s %s %q %q %q", name, ev.Kind, ev.Status, ev.Title, ev.Artifact, ev.Ref)
		}
	}

	fe := loadEvent(t, "helmrelease_uninstall.json")
	fe.Reason, fe.Severity = "UninstallFailed", "error"
	if ev, _, _ := Normalize(fe, testNow); ev.Kind != model.KindRemoval || ev.Status != model.StatusFailed {
		t.Errorf("a failed uninstall: %s %s", ev.Kind, ev.Status)
	}

	// Objects that aren't pruned stay behind when their Kustomization goes.
	fe = loadEvent(t, "kustomization_finalized.json")
	fe.Message += "\nConfigMap/apps/kept skipped"
	if ev, _, _ := Normalize(fe, testNow); ev.Kind != model.KindRemoval {
		t.Errorf("one of two objects deleted: %s", ev.Kind)
	}
	if ev, _, _ := Normalize(loadEvent(t, "kustomization_finalized_kept.json"), testNow); ev.Kind != model.KindDeploy {
		t.Errorf("no object deleted: %s", ev.Kind)
	}
}
