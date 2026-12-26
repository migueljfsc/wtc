package flux

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/template"

	"gopkg.in/yaml.v3"

	"github.com/migueljfsc/wtc/internal/normalize"
)

// reporters are the kinds of objects that say what they change, in the order that an
// Alert lists them.
var reporters = []string{"Kustomization", "HelmRelease", "ImageUpdateAutomation"}

// Reporter is a kind of Flux objects in a namespace. An Alert has to name both, since
// Flux knows no wildcard for namespaces.
type Reporter struct {
	Kind      string
	Namespace string
	Names     []string
}

// EventSource is the line of an Alert that covers them.
func (r Reporter) EventSource() string {
	return fmt.Sprintf("- { kind: %s, name: '*', namespace: %s }", r.Kind, scalar(r.Namespace))
}

// clusterObject is what counts of a Flux object, or of an Alert.
type clusterObject struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name      string            `json:"name"`
		Namespace string            `json:"namespace"`
		Labels    map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		Suspend     bool   `json:"suspend"`
		Severity    string `json:"eventSeverity"`
		ProviderRef struct {
			Name string `json:"name"`
		} `json:"providerRef"`
		EventSources []struct {
			Kind        string            `json:"kind"`
			Name        string            `json:"name"`
			Namespace   string            `json:"namespace"`
			MatchLabels map[string]string `json:"matchLabels"`
		} `json:"eventSources"`
	} `json:"spec"`
}

// InUse are the Flux objects of a cluster.
type InUse struct {
	objects, alerts []clusterObject
}

var errNoObjects = errors.New("found no Flux objects in the input; pipe in what `kubectl get ks,hr -A -o json` prints")

// ReadInUse reads a list as kubectl prints it.
func ReadInUse(r io.Reader) (*InUse, error) {
	var list struct {
		clusterObject
		Items []clusterObject `json:"items"`
	}
	if err := json.NewDecoder(r).Decode(&list); err != nil {
		return nil, fmt.Errorf("%w (%w)", errNoObjects, err)
	}
	u := &InUse{}
	for _, o := range append(list.Items, list.clusterObject) {
		switch {
		case o.Kind == "Alert":
			u.alerts = append(u.alerts, o)
		case slices.Contains(reporters, o.Kind):
			u.objects = append(u.objects, o)
		}
	}
	if len(u.objects) == 0 {
		return nil, errNoObjects
	}
	return u, nil
}

// Len is the number of objects.
func (u *InUse) Len() int { return len(u.objects) }

// Reporters groups the objects by kind and namespace.
func (u *InUse) Reporters() []Reporter { return reportersOf(u.objects) }

func reportersOf(objects []clusterObject) []Reporter {
	var out []Reporter
	for _, o := range objects {
		i := slices.IndexFunc(out, func(r Reporter) bool { return r.Kind == o.Kind && r.Namespace == o.Metadata.Namespace })
		if i < 0 {
			i = len(out)
			out = append(out, Reporter{Kind: o.Kind, Namespace: o.Metadata.Namespace})
		}
		out[i].Names = append(out[i].Names, o.Metadata.Name)
	}
	slices.SortFunc(out, func(a, b Reporter) int {
		return cmp.Or(cmp.Compare(slices.Index(reporters, a.Kind), slices.Index(reporters, b.Kind)), cmp.Compare(a.Namespace, b.Namespace))
	})
	return out
}

// Skip leaves out the namespaces that one of the globs matches. Whatever creates and
// deletes a namespace, such as one for a preview, has to do so with its Alert, too.
func (u *InUse) Skip(namespaces []string) error {
	for _, glob := range namespaces {
		re, err := normalize.CompileGlob(glob)
		if err != nil {
			return err
		}
		u.objects = slices.DeleteFunc(u.objects, func(o clusterObject) bool { return re.MatchString(o.Metadata.Namespace) })
	}
	if len(u.objects) == 0 {
		return errors.New("no Flux objects are left without the namespaces to skip")
	}
	return nil
}

// NotCovered lists the objects that no Alert for the provider tells wtc about.
func (u *InUse) NotCovered(provider string) ([]Reporter, error) {
	alerts := slices.DeleteFunc(slices.Clone(u.alerts), func(a clusterObject) bool { return a.Spec.ProviderRef.Name != provider })
	if len(alerts) == 0 {
		return nil, fmt.Errorf("found no Alert for the provider %q in the input; pipe in what `kubectl get ks,hr,alerts -A -o json` prints", provider)
	}
	return reportersOf(slices.DeleteFunc(slices.Clone(u.objects), func(o clusterObject) bool {
		return slices.ContainsFunc(alerts, func(a clusterObject) bool { return a.covers(o) })
	})), nil
}

// covers reports whether an Alert passes on everything about the object. With the
// severity "error" it leaves out what works.
func (a clusterObject) covers(o clusterObject) bool {
	if a.Spec.Suspend || cmp.Or(a.Spec.Severity, "info") != "info" {
		return false
	}
	for _, s := range a.Spec.EventSources {
		if s.Kind != o.Kind || cmp.Or(s.Namespace, a.Metadata.Namespace) != o.Metadata.Namespace || s.Name != "*" && s.Name != o.Metadata.Name {
			continue
		}
		labelled := true
		for k, v := range s.MatchLabels {
			labelled = labelled && o.Metadata.Labels[k] == v
		}
		if labelled {
			return true
		}
	}
	return false
}

// AlertOptions say where the Alert is and where it sends the events.
type AlertOptions struct {
	Name      string // of the Provider and the Alert
	Namespace string // of both
	Cluster   string // what the cluster is called in wtc
	Address   string // of /ingest/flux
}

// scalar writes a string so that YAML doesn't take it for a number or a boolean.
func scalar(s string) string {
	b, err := yaml.Marshal(s)
	if err != nil {
		return fmt.Sprintf("%q", s) // can't be: every string is one in YAML
	}
	return strings.TrimSpace(string(b))
}

var alertTemplate = template.Must(template.New("alert").Funcs(template.FuncMap{"yaml": scalar}).Parse(
	`# Sends what Flux does in this cluster to wtc. Written by ` + "`wtc init flux`" + `, which lists the
# namespaces that have Flux objects. Run it again when there are others.
#
# The key is sources.flux.hmac_key in wtc's config. Create the secret once:
#   kubectl -n {{.Namespace}} create secret generic {{.Name}}-hmac --from-literal=token="$WTC_FLUX_HMAC_KEY"
#
# Before Flux 2.10, write v1beta3 instead of v1 in both apiVersion lines.
apiVersion: notification.toolkit.fluxcd.io/v1
kind: Provider
metadata:
  name: {{yaml .Name}}
  namespace: {{yaml .Namespace}}
spec:
  type: generic-hmac
  address: {{yaml .Address}}
  secretRef:
    name: {{.Name}}-hmac
---
apiVersion: notification.toolkit.fluxcd.io/v1
kind: Alert
metadata:
  name: {{yaml .Name}}
  namespace: {{yaml .Namespace}}
spec:
  providerRef:
    name: {{yaml .Name}}
  eventSeverity: info
  eventMetadata:
    cluster: {{yaml .Cluster}}
  eventSources:
{{- range .Reporters}}
    {{.EventSource}}
{{- end}}
`))

// Alert writes the Provider and the Alert that tell wtc about all of the objects.
func (u *InUse) Alert(w io.Writer, o AlertOptions) error {
	return alertTemplate.Execute(w, struct {
		AlertOptions
		Reporters []Reporter
	}{o, u.Reporters()})
}
