package flux

import (
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

// A preview says which pull request and commit it is made of, in annotations that Flux
// copies into its events.
func TestGoldenPreview(t *testing.T) {
	const first, second = "1111111aaaaaaa1111111aaaaaaa1111111aaaaa", "3333333ccccccc3333333ccccccc3333333ccccc"
	for _, tt := range []struct {
		fixture string
		kind    model.Kind
		ref     string
		url     string
	}{
		{"helmrelease_preview_installed.json", model.KindDeploy, first, "https://shop-12.example.com"},
		{"helmrelease_preview_upgraded.json", model.KindDeploy, second, "https://shop-12.example.com"},
		{"helmrelease_preview_uninstalled.json", model.KindRemoval, second, ""}, // nothing to open any more
	} {
		ev, facts, _ := Normalize(loadEvent(t, tt.fixture), testNow)
		if err := ev.Validate(); err != nil {
			t.Fatal(err)
		}
		if ev.Kind != tt.kind || ev.Ref != tt.ref || ev.Artifact != "shop-12@6.9.0" || ev.URL != tt.url || ev.Actor != "dana" {
			t.Errorf("%s: %+v", tt.fixture, ev)
		}
		if facts.ChangeRequest != "12" || facts.Branch != "cart" {
			t.Errorf("%s: %+v", tt.fixture, facts)
		}
		if !strings.Contains(ev.Payload, `"change_request":"12"`) {
			t.Errorf("%s: payload %s", tt.fixture, ev.Payload)
		}
	}
	// Without annotations it is like any other release.
	ev, facts, _ := Normalize(loadEvent(t, "helmrelease_preview_by_namespace.json"), testNow)
	if ev.Ref != "" || ev.Actor != "flux" || facts.ChangeRequest != "" || strings.Contains(ev.Payload, "change_request") {
		t.Errorf("%+v, %+v", ev, facts)
	}
}

// People write annotations, so they can say anything.
func TestPreviewAnnotationsAreChecked(t *testing.T) {
	fe := loadEvent(t, "helmrelease_preview_installed.json")
	fe.Metadata["commit"], fe.Metadata["preview-url"], fe.Metadata["change_request"], fe.Metadata["author"] = "latest", "javascript:alert(1)", "", ""
	ev, facts, _ := Normalize(fe, testNow)
	if ev.Ref != "" || ev.URL != "" || facts.ChangeRequest != "" || ev.Actor != "flux" {
		t.Errorf("%+v, %+v", ev, facts)
	}
}

// Flux leaves out the branch of a source that is pinned to a commit.
func TestGoldenPinnedCommit(t *testing.T) {
	const commit = "fb3b01be30a3f353b221365cd3b4f9484a0885ea"
	fe := loadEvent(t, "kustomization_preview_pinned.json")
	ev, facts, first := Normalize(fe, testNow)
	if ev.Ref != commit || facts.ChangeRequest != "21" {
		t.Errorf("%+v, %+v", ev, facts)
	}
	delete(fe.Metadata, "commit")
	if ev, _, _ := Normalize(fe, testNow); ev.Ref != commit {
		t.Errorf("without the annotation: ref %q", ev.Ref)
	}
	// The manifests can stay the same while the application's commit changes.
	fe.Metadata["commit"] = "4444444ddddddd4444444ddddddd4444444ddddd"
	if ev, _, next := Normalize(fe, testNow); ev.Ref != fe.Metadata["commit"] || next.Same == first.Same || !strings.HasPrefix(next.Same, next.Object) {
		t.Errorf("ref %q, %+v after %+v", ev.Ref, next, first)
	}
}
