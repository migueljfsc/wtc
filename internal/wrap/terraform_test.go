package wrap

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// The files are what Terraform 1.16 and OpenTofu 1.13 wrote.
func TestTerraformCounts(t *testing.T) {
	const change, reconcile = model.KindInfraChange, model.KindReconcile
	for name, want := range map[string]struct {
		title string
		kind  model.Kind
		exit  string
	}{
		"terraform-applied":              {"(+1 ~0 -0)", change, "0"},
		"terraform-imported":             {"(+0 ~0 -0, 1 imported)", change, "0"},
		"terraform-destroyed":            {"(+0 ~0 -1)", change, "0"},
		"terraform-nothing":              {": nothing to do", reconcile, "0"},
		"terraform-outputs":              {": nothing to do", reconcile, "0"},
		"terraform-cancelled":            {": cancelled", reconcile, "1"},
		"terraform-failed":               {"(+0 ~0 -1)", change, "1"}, // so far
		"terraform-json-applied":         {"(+1 ~1 -0)", change, "0"},
		"terraform-json-nothing":         {": nothing to do", reconcile, "0"},
		"terraform-json-destroy-nothing": {": nothing to do", reconcile, "0"},
		"terraform-json-failed":          {"(+1 ~0 -1)", change, "1"}, // of a plan with 2 to add
		"tofu-nothing":                   {": nothing to do", reconcile, "0"},
		"tofu-forgotten":                 {"(+0 ~0 -2, 1 forgotten)", change, "0"},
		"tofu-json-applied":              {"(+1 ~1 -0)", change, "0"},
		"tofu-json-failed":               {"(+1 ~0 -1)", change, "1"},
	} {
		t.Run(name, func(t *testing.T) {
			file, err := filepath.Abs("../../testdata/terraform/" + name + ".txt")
			if err != nil {
				t.Fatal(err)
			}
			said, err := os.ReadFile(file) //nolint:gosec // a fixture
			if err != nil {
				t.Fatal(err)
			}
			c, st := newTestBackend(t)
			tf := fakeTerraform(t, "cat "+file+"\nexit "+want.exit)
			var out, errs bytes.Buffer
			Run(t.Context(), c, Options{Title: "network"}, []string{tf, "apply"}, &out, &errs)
			if !bytes.Equal(out.Bytes(), said) {
				t.Error("the output is another one")
			}
			events, _, err := st.ListEvents(t.Context(), store.Filter{Kinds: model.Kinds()})
			if err != nil || len(events) != 1 {
				t.Fatalf("%v, %v", events, err)
			}
			e := events[0]
			if got := strings.TrimSpace(strings.TrimPrefix(e.Title, "network")); got != want.title || e.Kind != want.kind || e.Source != model.SourceTerraform {
				t.Errorf("%s: %q, want %s: %q", e.Kind, got, want.kind, want.title)
			}
			for _, detail := range []string{"terraform_data", "5f1ab09c", "local-exec"} {
				if strings.Contains(e.Payload, detail) {
					t.Errorf("stored %s", e.Payload)
				}
			}
		})
	}
}

// Before it has changed anything, a failed run has nothing to count.
func TestTerraformFailsEarly(t *testing.T) {
	for _, said := range []string{"Error: Value for undeclared variable", "Plan: 3 to add, 0 to change, 0 to destroy.",
		`{"@message":"Plan: 3 to add, 0 to change, 0 to destroy.","changes":{"add":3,"change":0,"remove":0,"operation":"plan"},"type":"change_summary"}`} {
		c, st := newTestBackend(t)
		var out, errs bytes.Buffer
		Run(t.Context(), c, Options{Title: "network"}, []string{fakeTerraform(t, "echo '"+said+"'\nexit 1"), "apply"}, &out, &errs)
		if e := onlyEvent(t, st); e.Title != "network" || e.Status != model.StatusFailed || e.Kind != model.KindInfraChange || strings.Contains(e.Payload, "tf_") {
			t.Errorf("%s: %+v", said, e)
		}
	}
}

// Actions of providers change something without a resource.
func TestTerraformActions(t *testing.T) {
	for said, want := range map[string]string{
		"Apply complete! Resources: 0 added, 0 changed, 0 destroyed. Actions: 1 invoked.":            "network (+0 ~0 -0, 1 invoked)",
		"Destroy complete! Resources: 2 destroyed. Actions: 3 invoked, 1 failed.":                    "network (+0 ~0 -2, 3 invoked, 1 failed)",
		"Apply complete! Resources: 1 imported, 2 added, 0 changed, 0 destroyed. Actions: 0 invoked": "network (+2 ~0 -0, 1 imported)",
	} {
		c, st := newTestBackend(t)
		var out, errs bytes.Buffer
		Run(t.Context(), c, Options{Title: "network"}, []string{fakeTerraform(t, "echo '"+said+"'"), "apply"}, &out, &errs)
		if e := onlyEvent(t, st); e.Title != want {
			t.Errorf("%s: %q, want %q", said, e.Title, want)
		}
	}
}
