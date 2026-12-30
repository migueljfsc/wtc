package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func initFlux(t *testing.T, in string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := newRootCmd()
	var out, errOut bytes.Buffer
	cmd.SetIn(strings.NewReader(in))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"init", "flux"}, args...))
	err = cmd.ExecuteContext(t.Context())
	return out.String(), errOut.String(), err
}

func TestInitFlux(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/flux/kubectl_get_ks_hr.json")
	if err != nil {
		t.Fatal(err)
	}
	in := string(raw)
	out, notes, err := initFlux(t, in, "--cluster", "prod-eu", "--address", "https://wtc.example.com/")
	if err != nil || !strings.Contains(out, "address: https://wtc.example.com/ingest/flux\n") || !strings.Contains(out, "cluster: prod-eu\n") ||
		!strings.Contains(out, `- { kind: Kustomization, name: '*', namespace: "2048" }`) {
		t.Errorf("%v\n%s", err, out)
	}
	// Notes for people don't end up in the file.
	if !strings.Contains(notes, "match: { source: flux, cluster: prod-eu }") || strings.Contains(out, "match:") {
		t.Errorf("%s", notes)
	}
	out, _, err = initFlux(t, in, "--cluster", "a", "--skip-namespace", "bill*", "--skip-namespace", "2048")
	if err != nil || strings.Contains(out, "billing") || strings.Contains(out, "2048") || !strings.Contains(out, "namespace: shop") {
		t.Errorf("%v\n%s", err, out)
	}
	if _, _, err := initFlux(t, in, "--cluster", "a", "--skip-namespace", "*"); err == nil || !strings.Contains(err.Error(), "skip") {
		t.Errorf("without any namespace: %v", err)
	}
	if _, _, err := initFlux(t, in); err == nil || !strings.Contains(err.Error(), "cluster") {
		t.Errorf("without a cluster: %v", err)
	}
	if _, _, err := initFlux(t, in, "--cluster", "a", "--address", "wtc.example.com"); err == nil || !strings.Contains(err.Error(), "http") {
		t.Errorf("without a scheme: %v", err)
	}

	for cluster, env := range map[string]string{"staging": "staging", "prod-eu": "prod", "eu_production_1": "production", "falkenstein": "falkenstein", "product": "product"} {
		if _, notes, _ := initFlux(t, in, "--cluster", cluster); !strings.Contains(notes, "set:   { env: "+env+" }") {
			t.Errorf("%s: %s", cluster, notes)
		}
	}

	alert := `{"kind":"Alert","metadata":{"name":"wtc","namespace":"flux-system"},"spec":{"providerRef":{"name":"wtc"},"eventSources":[{"kind":"Kustomization","name":"*","namespace":"2048"}%s]}}`
	with := func(more string) string {
		return strings.Replace(in, `"items": [`, `"items": [`+strings.Replace(alert, "%s", more, 1)+",", 1)
	}
	out, _, err = initFlux(t, with(""), "--check")
	if err == nil || !strings.Contains(out, "- { kind: HelmRelease, name: '*', namespace: shop }") || !strings.Contains(out, "invoices") || strings.Contains(out, "2048") {
		t.Errorf("%v\n%s", err, out)
	}
	out, _, err = initFlux(t, with(`,{"kind":"HelmRelease","name":"*","namespace":"shop"},{"kind":"Kustomization","name":"*","namespace":"billing"},{"kind":"OCIRepository","name":"*","namespace":"flux-system"},{"kind":"OCIRepository","name":"*","namespace":"shop"}`), "--check")
	if err != nil || !strings.Contains(out, "covers all 5 ") {
		t.Errorf("%v\n%s", err, out)
	}
}
