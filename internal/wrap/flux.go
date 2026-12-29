package wrap

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// keeper is the Flux object that applies a workload from git. It puts its own version back
// when somebody deploys another one by hand.
type keeper struct{ kind, namespace, name string }

func (k keeper) String() string {
	if k == (keeper{}) {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s", k.kind, k.namespace, k.name)
}

// keeperOf reads from the metadata of a workload what applies it. The annotations are those
// that keep Flux from changing what is there.
func keeperOf(labels, annotations map[string]string) keeper {
	is := func(annotation string, values ...string) bool {
		return slices.ContainsFunc(values, func(v string) bool { return strings.EqualFold(annotations[annotation], v) })
	}
	const kustomize, helm = "kustomize.toolkit.fluxcd.io/", "helm.toolkit.fluxcd.io/"
	switch {
	case labels[helm+"name"] != "" && !is(helm+"driftDetection", "disabled"):
		return keeper{"HelmRelease", labels[helm+"namespace"], labels[helm+"name"]}
	case labels[kustomize+"name"] != "" && !is(kustomize+"reconcile", "disabled") && !is(kustomize+"ssa", "IfNotPresent", "Ignore"):
		return keeper{"Kustomization", labels[kustomize+"namespace"], labels[kustomize+"name"]}
	}
	return keeper{}
}

// plural is how kubectl calls a kind of objects, without mistaking those of others for it.
var plural = map[string]string{
	"Kustomization": "kustomizations.kustomize.toolkit.fluxcd.io",
	"HelmRelease":   "helmreleases.helm.toolkit.fluxcd.io",
}

// aboveImage matches the JSON pointers to an image of a workload or CronJob, and to
// everything that it is a part of.
var aboveImage = regexp.MustCompile(`^(/spec(/jobTemplate(/spec)?)?(/template(/spec(/(initC|c)ontainers(/[^/]+(/image)?)?)?)?)?)?/?$`)

// keeperSpec is what tells whether a Flux object undoes what is done by hand, and when.
type keeperSpec struct {
	Interval string `json:"interval"`
	Suspend  bool   `json:"suspend"`
	Ignore   []struct {
		Paths []string `json:"paths"`
	} `json:"ignore"`
	DriftDetection struct {
		Mode string `json:"mode"`
	} `json:"driftDetection"`
}

// undoes reports whether the object puts its own version back. What Helm installed stays
// changed until the next upgrade, unless the HelmRelease looks for that.
func (k keeper) undoes(spec *keeperSpec) bool {
	if k.kind == "HelmRelease" {
		return spec != nil && spec.DriftDetection.Mode == "enabled"
	}
	if spec == nil {
		return true // nobody lets us look, but that is what it is for
	}
	for _, rule := range spec.Ignore {
		if slices.ContainsFunc(rule.Paths, aboveImage.MatchString) {
			return false
		}
	}
	return true
}

// note tells whoever runs the command that it won't last, and what to do about that.
func (k keeper) note(spec *keeperSpec, workloads []string) string {
	within := ""
	if spec != nil {
		if spec.Suspend {
			return ""
		}
		if spec.Interval != "" {
			within = " within " + spec.Interval
		}
	}
	return fmt.Sprintf("Flux will undo this%s, since %s %s/%s manages %s. To keep it until it is in git: flux suspend %s %s -n %s",
		within, k.kind, k.namespace, k.name, strings.Join(workloads, ", "), strings.ToLower(k.kind), k.name, k.namespace)
}

// askKeepers finds out which workloads Flux won't leave as they are. It takes the others'
// keeper from them, and returns what there is to say about that.
func askKeepers(ctx context.Context, tool string, connection []string, found []workload) (notes []string) {
	var keepers []keeper
	of := map[keeper][]string{}
	for _, w := range found {
		if w.keeper == (keeper{}) {
			continue
		}
		if of[w.keeper] == nil {
			keepers = append(keepers, w.keeper)
		}
		of[w.keeper] = append(of[w.keeper], w.name)
	}
	for _, k := range keepers {
		var object struct {
			Spec *keeperSpec `json:"spec"`
		}
		query := slices.Concat([]string{"get", plural[k.kind], k.name}, connection, []string{"-n", k.namespace, "-o", "json"})
		_ = json.Unmarshal(ask(ctx, tool, query...), &object) // no answer is one, too
		if !k.undoes(object.Spec) {
			for i := range found {
				if found[i].keeper == k {
					found[i].keeper = keeper{}
				}
			}
			continue
		}
		if note := k.note(object.Spec, of[k]); note != "" {
			notes = append(notes, note)
		}
	}
	return notes
}
