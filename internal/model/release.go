package model

import "time"

// Release is what is known of a Flux HelmRelease between its events. They name the
// chart's version but no commit, which only the Kustomization knows that applied the
// release.
type Release struct {
	Cluster, Namespace, Name string
	Kustomization            string // namespace/name of the one that applies it, "" = unknown

	Applied   string    // the last commit that changed the HelmRelease
	Values    string    // a later one that may have changed its values, "" = none
	AppliedAt time.Time // when the later of both was applied
	Prior     string    // the one that it replaced, "" = unknown
	PriorAt   time.Time
	Waiting   int // commits that changed it since the last install or upgrade

	Chart   string // the commit of the last install's or upgrade's chart, "" = not from git
	Last    string // the commit that the last install or upgrade was about, "" = unknown
	Running string // of the last one that worked

	// An install or upgrade that brought nothing new, as it seems. The event with its
	// commit may still be on the way.
	Early       string // id of its event, "" = none
	EarlyAt     time.Time
	EarlyFailed bool
}
