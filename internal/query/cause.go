package query

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// Cause is what an alert's notification says about where it came from.
type Cause struct {
	Event     *model.Event  `json:"event,omitempty"`              // the likeliest change; nil when none fits
	Reasons   []string      `json:"reasons,omitempty"`            // why, as in BlastSuspect
	Others    int           `json:"others"`                       // further changes that would fit
	Brought   int           `json:"brought,omitempty"`            // how many changes a deploy brought, if that is known
	WindowMS  int64         `json:"window_ms"`                    // how far back it looked
	LastQuiet *QuietVersion `json:"last_quiet_version,omitempty"` // what to go back to
}

// NoneFor says that nothing changed before the alert, for a cause without an event.
func (c *Cause) NoneFor(alert model.Event) string {
	return fmt.Sprintf("No change to %s in the %s before.", cmp.Or(alert.Env, alert.Service), model.Span(time.Duration(c.WindowMS)*time.Millisecond))
}

// QuietVersion is a version of a service that ran in an environment without an
// alert on that service beginning. That is all it says: nobody checked it was good.
type QuietVersion struct {
	Version string      `json:"version"`
	Event   model.Event `json:"event"`  // the deploy that brought it
	RanMS   int64       `json:"ran_ms"` // until the next version replaced it
}

// quietDeploys is how many deploys back the search for a quiet version goes.
const quietDeploys = 50

// altersSystems are the kinds that change what runs. A build or a merge can't
// break an environment by itself.
var altersSystems = map[model.Kind]bool{
	model.KindDeploy: true, model.KindRollback: true, model.KindConfigChange: true,
	model.KindInfraChange: true, model.KindSchemaChange: true, model.KindManual: true, model.KindRemoval: true,
}

// AlertCause picks the one change to name next to an alert. It ranks like Blast
// but is stricter, since a message reads as a verdict: the change must have
// altered what runs, in the alert's environment or, when that is unknown, its
// service. It returns nil for an alert that has neither.
func AlertCause(ctx context.Context, st *store.Store, tags *normalize.TagResolver, alert model.Event) (*Cause, error) {
	if alert.Env == "" && alert.Service == "" {
		return nil, nil
	}
	r, err := rank(ctx, st, BlastInput{Anchor: &alert, TS: alert.Began(), Limit: blastMaxLimit})
	if err != nil {
		return nil, err
	}
	c := &Cause{WindowMS: r.WindowMS}
	for _, s := range r.Suspects {
		fits := slices.Contains(s.Event.Envs(), alert.Env)
		if alert.Env == "" {
			fits = slices.Contains(s.Event.Services(), alert.Service)
		}
		switch {
		case !fits || !altersSystems[s.Event.Kind]:
		case c.Event == nil:
			c.Event, c.Reasons = withoutBody(s.Event), s.Reasons
		default:
			c.Others++
		}
	}
	if c.Event == nil {
		return c, nil
	}
	if c.LastQuiet, err = lastQuiet(ctx, st, *c.Event, alert.Began().Add(-DefaultBlastWindow)); err != nil {
		return nil, err
	}
	report, err := AboutEvent(ctx, st, tags, nil, *c.Event)
	if err != nil {
		return nil, err
	}
	c.Event = withoutBody(report.Event)
	if b := report.Brought; b != nil && !b.Back {
		c.Brought = b.Total
	}
	return c, nil
}

// lastQuiet finds the newest version that ran before the suspected deploy without
// an alert on its service beginning. It returns nil when there is none, or when
// the suspect's own version was already running at from: then the deploy changed
// something else.
func lastQuiet(ctx context.Context, st *store.Store, suspect model.Event, from time.Time) (*QuietVersion, error) {
	if !suspect.Kind.Deploys() || suspect.Env == "" || suspect.Service == "" || versionOf(suspect) == "" {
		return nil, nil
	}
	f := store.Filter{
		Kinds:    deployKinds,
		Statuses: []string{string(model.StatusSucceeded)},
		Envs:     []string{suspect.Env},
		Services: []string{suspect.Service},
		Until:    suspect.TS,
		Limit:    quietDeploys,
	}
	f.Clusters = maybeOn(suspect.Cluster)
	deploys, _, err := st.ListEvents(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("earlier deploys: %w", err)
	}

	type run struct {
		deploy     model.Event // the first with this version
		start, end time.Time
	}
	runs := []run{{deploy: suspect, start: suspect.TS}} // newest first
	for _, d := range deploys {
		last := &runs[len(runs)-1]
		switch {
		case d.ID == suspect.ID || versionOf(d) == "":
		case sameVersion(d, last.deploy):
			last.deploy, last.start = d, d.TS
		default:
			runs = append(runs, run{deploy: d, start: d.TS, end: last.start})
		}
	}
	if runs[0].start.Before(from) || len(runs) == 1 {
		return nil, nil
	}

	// Newest first, and under their end once resolved, so none is missed for
	// having outlasted its version.
	alerts, more, err := st.ListEvents(ctx, store.Filter{
		Kinds:    []string{string(model.KindAlert)},
		Envs:     f.Envs,
		Services: f.Services,
		Since:    runs[len(runs)-1].start,
		Limit:    blastCandidateCap,
	})
	if err != nil {
		return nil, fmt.Errorf("earlier alerts: %w", err)
	}
	var known time.Time // alerts before this weren't read
	if more != "" {
		known = alerts[len(alerts)-1].TS
	}
	noisy := func(r run) bool {
		if r.start.Before(known) {
			return true
		}
		for _, a := range alerts {
			elsewhere := a.Cluster != "" && suspect.Cluster != "" && a.Cluster != suspect.Cluster
			if began := a.Began(); !elsewhere && !began.Before(r.start) && began.Before(r.end) {
				return true
			}
		}
		return false
	}
	for _, r := range runs[1:] {
		if !sameVersion(r.deploy, suspect) && !noisy(r) {
			img, err := imagesNear(ctx, st, []model.Event{r.deploy, suspect})
			if err != nil {
				return nil, fmt.Errorf("its image: %w", err)
			}
			version := img.label(r.deploy)
			if manifestsOnly(r.deploy) && version == img.label(suspect) { // the manifests make the difference
				version += ", commit " + short(r.deploy.Ref)
			}
			return &QuietVersion{Version: version, Event: *withoutBody(r.deploy), RanMS: r.end.Sub(r.start).Milliseconds()}, nil
		}
	}
	return nil, nil
}

// deployKinds is model.DeployKinds for a filter.
var deployKinds = []string{string(model.KindDeploy), string(model.KindRollback)}

// withoutBody drops the raw payload, which nobody needs to name a change.
func withoutBody(e model.Event) *model.Event {
	e.Payload, e.Facts = "", ""
	return &e
}

func sameVersion(a, b model.Event) bool {
	if a.Artifact != "" && b.Artifact != "" {
		// Other values of one chart are another version, too.
		return a.Artifact == b.Artifact && (chart(a) == "" || a.Ref == b.Ref) && sameImages(a, b)
	}
	return a.Ref != "" && a.Ref == b.Ref
}

// versionOf is what people call the version a deploy brought: the image tag, or
// the short revision when it names no image.
func versionOf(e model.Event) string {
	if e.Artifact == "" {
		return short(e.Ref)
	}
	image := e.Artifact[strings.LastIndex(e.Artifact, "/")+1:]
	if _, digest, ok := strings.Cut(image, "@"); ok {
		_, sum, ok := strings.Cut(digest, ":")
		if !ok {
			return e.Artifact // a chart and its version
		}
		if image, _, _ = strings.Cut(image, "@"); !strings.Contains(image, ":") {
			return short(sum)
		}
	}
	if _, tag, ok := strings.Cut(image, ":"); ok {
		return tag
	}
	return e.Artifact
}
