package model

import "time"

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

// Key is how the dedup keys of all entries about it begin.
func (r Reconciler) Key() string { return "flux:" + r.Cluster + ":" + r.Object + ":" }
