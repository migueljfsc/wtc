package flux

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func inUse(t *testing.T, manifests ...string) *InUse {
	t.Helper()
	raw, err := os.ReadFile("../../../testdata/flux/kubectl_get_ks_hr.json")
	if err != nil {
		t.Fatal(err)
	}
	// As `kubectl get ks,hr,alerts` has them: more items in the same list.
	for _, m := range manifests {
		raw = bytes.Replace(raw, []byte(`"items": [`), []byte(`"items": [`+m+`,`), 1)
	}
	u, err := ReadInUse(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestAlertForAllNamespaces(t *testing.T) {
	var b strings.Builder
	if err := inUse(t).Alert(&b, AlertOptions{Name: "wtc", Namespace: "flux-system", Cluster: "on", Address: "https://wtc.example.com/ingest/flux"}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if strings.Contains(out, "secret-value") {
		t.Error("the values of a HelmRelease are nobody's business")
	}
	dec := yaml.NewDecoder(strings.NewReader(out))
	var provider, alert struct {
		Kind     string
		Metadata struct{ Name, Namespace string }
		Spec     struct {
			Type, Address, EventSeverity string                `yaml:",omitempty"`
			Severity                     string                `yaml:"eventSeverity"`
			ProviderRef                  struct{ Name string } `yaml:"providerRef"`
			SecretRef                    struct{ Name string } `yaml:"secretRef"`
			EventMetadata                map[string]any        `yaml:"eventMetadata"`
			EventSources                 []map[string]any      `yaml:"eventSources"`
		}
	}
	if err := dec.Decode(&provider); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := dec.Decode(&alert); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if provider.Kind != "Provider" || provider.Metadata.Namespace != "flux-system" || provider.Spec.Type != "generic-hmac" ||
		provider.Spec.Address != "https://wtc.example.com/ingest/flux" || provider.Spec.SecretRef.Name != "wtc-hmac" {
		t.Errorf("%+v", provider)
	}
	if alert.Kind != "Alert" || alert.Spec.ProviderRef.Name != provider.Metadata.Name || alert.Spec.Severity != "info" || alert.Spec.EventMetadata["cluster"] != "on" {
		t.Errorf("%+v", alert)
	}
	var sources []string
	for _, s := range alert.Spec.EventSources {
		ns, _ := s["namespace"].(string) // not a number
		sources = append(sources, s["kind"].(string)+"/"+ns+"/"+s["name"].(string))
	}
	if want := []string{"Kustomization/2048/*", "Kustomization/billing/*", "HelmRelease/shop/*"}; !slices.Equal(sources, want) {
		t.Errorf("%q, want %q", sources, want)
	}
}

func TestNotCovered(t *testing.T) {
	alert := func(spec string) string {
		return `{"apiVersion":"notification.toolkit.fluxcd.io/v1","kind":"Alert","metadata":{"name":"wtc","namespace":"billing"},"spec":{"providerRef":{"name":"wtc"},` + spec + `}}`
	}
	const (
		web      = "Kustomization/2048 web"
		invoices = "Kustomization/billing invoices"
		api      = "HelmRelease/shop api"
	)
	for _, tt := range []struct {
		name   string
		alerts []string
		want   []string
	}{
		{"its own namespace", []string{alert(`"eventSources":[{"kind":"Kustomization","name":"*"}]`)}, []string{web, api}},
		{"two alerts", []string{
			alert(`"eventSources":[{"kind":"Kustomization","name":"*"},{"kind":"Kustomization","name":"*","namespace":"2048"}]`),
			alert(`"eventSeverity":"info","eventSources":[{"kind":"HelmRelease","name":"api","namespace":"shop"}]`),
		}, nil},
		{"others", []string{alert(`"eventSources":[{"kind":"HelmRelease","name":"web","namespace":"shop"},{"kind":"GitRepository","name":"*","namespace":"2048"}]`)}, []string{web, invoices, api}},
		{"by label", []string{alert(`"eventSources":[{"kind":"HelmRelease","name":"*","namespace":"shop","matchLabels":{"team":"a"}},{"kind":"Kustomization","name":"*","matchLabels":{}}]`)}, []string{web, api}},
		{"only errors", []string{alert(`"eventSeverity":"error","eventSources":[{"kind":"Kustomization","name":"*"}]`)}, []string{web, invoices, api}},
		{"suspended", []string{alert(`"suspend":true,"eventSources":[{"kind":"Kustomization","name":"*"}]`)}, []string{web, invoices, api}},
	} {
		missing, err := inUse(t, tt.alerts...).NotCovered("wtc")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range missing {
			got = append(got, m.Kind+"/"+m.Namespace+" "+strings.Join(m.Names, " "))
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
	for name, u := range map[string]*InUse{"without any": inUse(t), "somebody else's": inUse(t, strings.Replace(alert(`"eventSources":[]`), `"providerRef":{"name":"wtc"}`, `"providerRef":{"name":"slack"}`, 1))} {
		if _, err := u.NotCovered("wtc"); err == nil || !strings.Contains(err.Error(), "alerts") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestReadInUseOfNothing(t *testing.T) {
	for _, in := range []string{"", "NAMESPACE NAME", `{"kind":"List","items":[]}`, `{"kind":"List","items":[{"kind":"Pod","metadata":{"name":"a","namespace":"b"}}]}`} {
		if u, err := ReadInUse(strings.NewReader(in)); err == nil || !strings.Contains(err.Error(), "kubectl get ks,hr -A -o json") {
			t.Errorf("%q: %+v, %v", in, u, err)
		}
	}
	// One object alone is no list.
	if u, err := ReadInUse(strings.NewReader(`{"kind":"Kustomization","metadata":{"name":"a","namespace":"b"}}`)); err != nil || len(u.Reporters()) != 1 {
		t.Errorf("%+v, %v", u, err)
	}
}
