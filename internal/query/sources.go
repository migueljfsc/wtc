package query

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// fetchSilence is longer than Flux ever waits before it tries again to fetch something, which
// is up to 15 minutes.
const fetchSilence = time.Hour

// failing finds the sources that Flux has not been able to fetch for a while, and the image
// automations that haven't worked for as long. Whatever it deploys stays as it is then, and
// nothing else says why: a HelmRelease whose chart version doesn't exist just waits.
func (o *overdue) failing(ctx context.Context, st *store.Store) ([]OverdueItem, error) {
	since := o.in.Now.Add(-overdueWindow)
	failed, err := st.FluxFailures(ctx, since, o.in.Now)
	if err != nil || len(failed) == 0 {
		return nil, err
	}
	deletions, err := st.FluxDeletions(ctx, since)
	if err != nil {
		return nil, err
	}
	var out []OverdueItem
	seen := set{}
	for _, e := range failed { // newest first
		cluster, object, ok := fluxObject(e)
		kind, name, _ := strings.Cut(object, "/")
		check := CheckNotFetched
		if kind == model.FluxImageAutomation {
			check = CheckNotUpdated
		}
		if !ok || check == CheckNotFetched && !model.IsFluxSource(kind) || seen[cluster+":"+object] {
			continue
		}
		seen.add(cluster + ":" + object)
		if o.in.Now.Sub(e.TS) <= lateFloor || o.fellSilent(e) {
			continue
		}
		last, err := st.LatestByKey(ctx, model.Reconciler{Cluster: cluster, Object: object}.Key(), o.in.Now)
		if err != nil {
			return nil, err
		}
		if last == nil || last.ID != e.ID {
			continue // it works again
		}
		var releases []string
		if kind == "HelmChart" {
			releases = releasesOf(name)
		}
		if deletedSince(e, deletions, append(releases, object)) {
			continue
		}
		release, err := o.latestOf(ctx, st, cluster, releases)
		if err != nil {
			return nil, err
		}
		if release != nil {
			if release.Status == model.StatusSucceeded && release.TS.After(e.TS) {
				continue // it waits for its chart, so it got that, or it was removed
			}
			e.Service, e.Env, e.Owner = release.Service, release.Env, release.Owner
		}
		p := place{e.Service, e.Env}
		if e.Env != "" && !o.lasting(e.Env) || o.removed[p].After(e.TS) || o.goneEnvs[p.env].After(e.TS) || o.goneClusters[e.Cluster].After(e.TS) {
			continue
		}
		i := o.item(check, e, e.TS, lateFloor)
		i.Object, i.What = object, strings.Replace(object, "/", " ", 1)
		if i.Env == "" && cluster != "" {
			i.What += " in " + cluster
		}
		i.Detail = "failing for " + o.ago(e.TS)
		i.Reason = cmp.Or(strings.TrimSpace(e.Attempts().LastMessage), Reason(e))
		if _, stopped := o.halted[p]; !stopped && check == CheckNotFetched {
			o.halted[p] = i
		}
		out = append(out, i)
	}
	return out, nil
}

// deletedSince reports whether Flux says that it deleted one of the objects after a failure.
func deletedSince(e model.Event, deletions []model.Event, objects []string) bool {
	return slices.ContainsFunc(deletions, func(d model.Event) bool {
		return d.Cluster == e.Cluster && d.TS.After(e.TS) &&
			slices.ContainsFunc(objects, func(o string) bool { return strings.Contains(d.Payload, o+" deleted") })
	})
}

// latestOf is the latest entry about the first of the objects that has any.
func (o *overdue) latestOf(ctx context.Context, st *store.Store, cluster string, objects []string) (*model.Event, error) {
	for _, object := range objects {
		e, err := st.LatestByKey(ctx, model.Reconciler{Cluster: cluster, Object: object}.Key(), o.in.Now)
		if err != nil || e != nil {
			return e, err
		}
	}
	return nil, nil
}

// givesUp matches the key of a failure that Flux doesn't try again after, since only a change
// of the object can repair it. An ImagePolicy that is denied access does try again.
var givesUp = regexp.MustCompile(`(?:ImageUpdateAutomation/[^:]+::AccessDenied|` +
	`:(?:\w*Invalid\w*|UnsupportedSourceKind|ValuesFilesError|MetadataPatchError|IntervalNotConfigured|RemovedTemplateField))` +
	`:[0-9]{4}-[0-9T:.Z-]+$`)

// fellSilent reports whether something doesn't repeat its failure any more, although others in
// its cluster still report. Flux doesn't say when one was suspended or deleted.
func (o *overdue) fellSilent(e model.Event) bool {
	if givesUp.MatchString(e.DedupKey) {
		return false
	}
	s := Stream{string(e.Source), e.Cluster}
	heard := o.in.Heard[s]
	for _, other := range slices.Backward(o.events) {
		if (Stream{string(other.Source), other.Cluster}) == s {
			if other.TS.After(heard) {
				heard = other.TS
			}
			break
		}
	}
	last := e.TS
	if a := e.Attempts(); a.Last.After(last) {
		last = a.Last
	}
	return heard.Sub(last) > fetchSilence
}

// fluxObject is what an entry of Flux is about, such as GitRepository/shop/api.
func fluxObject(e model.Event) (cluster, object string, ok bool) {
	m := aboutObject.FindStringSubmatch(e.DedupKey)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// releasesOf are the HelmReleases that Flux can have made a HelmChart for. It calls that
// <namespace>-<name> of the release, both of which can have dashes themselves.
func releasesOf(chart string) []string {
	_, name, _ := strings.Cut(chart, "/") // the namespace is that of the repository
	var out []string
	for i, c := range name {
		if c == '-' {
			out = append(out, fmt.Sprintf("HelmRelease/%s/%s", name[:i], name[i+1:]))
		}
	}
	return out
}
