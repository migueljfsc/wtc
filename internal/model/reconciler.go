package model

import (
	"slices"
	"time"
)

// Reconciler is an object in a cluster that reports each time it runs and says when it
// runs next. Whoever suspends or deletes it leaves nothing but silence.
type Reconciler struct {
	Cluster string
	Object  string // such as Kustomization/shop/api
	Every   time.Duration
	Heard   time.Time // the last time, whatever it said
	// Expected is when it had to be heard of the next time: usually the same as Heard. After
	// an outage of what passes the messages on, it is the end of that.
	Expected time.Time
}

// FluxSources are the kinds of Flux objects that only fetch or find what others apply.
var FluxSources = []string{
	"GitRepository", "OCIRepository", "HelmRepository", "HelmChart", "Bucket",
	"ArtifactGenerator", "ExternalArtifact", "ImageRepository", "ImagePolicy",
}

// FluxImageAutomation is the kind of the Flux objects that commit new image tags to git.
const FluxImageAutomation = "ImageUpdateAutomation"

// IsFluxSource reports whether the kind is one of them.
func IsFluxSource(kind string) bool { return slices.Contains(FluxSources, kind) }

// Key is how the dedup keys of all entries about it begin.
func (r Reconciler) Key() string { return "flux:" + r.Cluster + ":" + r.Object + ":" }
