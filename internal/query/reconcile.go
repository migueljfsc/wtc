package query

import (
	"path"
	"regexp"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
)

// StillFailing is an object that an earlier commit broke, and that fails with this one
// for the same reason.
type StillFailing struct {
	Env    string `json:"env"`
	Object string `json:"object"` // such as "Kustomization api"
}

var (
	// reporting matches a changed object that says itself what becomes of it.
	reporting = regexp.MustCompile(`^((?:HelmRelease|Kustomization)/\S+) `)
	// aboutObject matches the dedup key of an entry about a Flux object. The name of its
	// cluster can have colons and slashes, such as the ARN of an EKS cluster.
	aboutObject = regexp.MustCompile(`^flux:(.*?):(\w+/[^/:]*/[^/:]+):`)
)

// objectName turns "Kustomization/shop/api" into "Kustomization api".
func objectName(object string) string {
	kind, _, _ := strings.Cut(object, "/")
	return kind + " " + path.Base(object)
}

// reconciled is what is known of a commit in the environments that applied it, other
// than its deploys.
type reconciled struct {
	unchanged set            // where it changed nothing
	handed    map[string]set // by env, objects that got it and haven't said anything about it
	failing   map[string]set // by env, objects that an earlier commit broke
}

// sumUp goes through the reconciles of one commit. If it is known which services the
// commit changes, others that fail are no reason to doubt that an environment has it.
func sumUp(reconciles []model.Event, services set) reconciled {
	r := reconciled{set{}, map[string]set{}, map[string]set{}}
	note := func(m map[string]set, env, object string) {
		if m[env] == nil {
			m[env] = set{}
		}
		m[env].add(objectName(object))
	}
	type place struct{ env, object string }
	heard := map[place]bool{}
	for _, e := range reconciles {
		if _, object, ok := fluxObject(e); ok {
			heard[place{e.Env, object}] = true
			if e.Status == model.StatusFailed && len(changedObjects(e)) == 0 && (len(services) == 0 || services[e.Service]) {
				note(r.failing, e.Env, object)
			}
		}
	}
	for _, e := range reconciles {
		changed := changedObjects(e)
		if len(changed) == 0 && e.Status == model.StatusSucceeded {
			r.unchanged.add(e.Env)
		}
		for _, o := range changed {
			if m := reporting.FindStringSubmatch(o); m != nil && !heard[place{e.Env, m[1]}] {
				note(r.handed, e.Env, m[1])
			}
		}
	}
	for env := range r.unchanged {
		if r.handed[env] != nil || r.failing[env] != nil {
			delete(r.unchanged, env)
		}
	}
	return r
}
