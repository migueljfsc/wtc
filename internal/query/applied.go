package query

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// Flux brings every commit of a repo to everything that it applies from there. Most of them
// change nothing in most places, so what was merged between two deploys isn't what the later
// one brought.

// settling is how long it can take until a commit got to everything in a cluster.
const settling = 10 * time.Minute

// cluster is one of those that an environment has.
type cluster struct{ env, name string }

// said is what Flux said about the commits that it brought to a cluster.
type said struct {
	rows     []store.Applied   // oldest first
	carriers map[string]string // the Kustomization that applies each HelmRelease
}

// saidIn looks that up once for all deploys there.
func (p *pending) saidIn(c cluster) (said, error) {
	s, ok := p.said[c]
	if ok {
		return s, nil
	}
	var err error
	if s.rows, err = p.st.AppliedIn(p.ctx, c.env, c.name, p.oldest, p.in.At); err != nil {
		return s, err
	}
	if s.carriers, err = p.st.Carriers(p.ctx, c.name); err != nil {
		return s, err
	}
	refs := set{}
	for _, a := range s.rows {
		refs.add(a.Ref)
	}
	if err := p.load(refs.sorted()); err != nil {
		return s, err
	}
	p.said[c] = s
	return s, nil
}

// quiet finds the commits that got to where a deploy went without changing anything there.
func (p *pending) quiet(d model.Event) (map[*node]bool, error) {
	_, object, ok := fluxObject(d)
	if !ok || d.Env == "" {
		return nil, nil
	}
	s, err := p.saidIn(cluster{d.Env, d.Cluster})
	if err != nil {
		return nil, err
	}
	l, heard := p.from.line, len(p.from.heard)
	if p.quietSince != heard { // the same commits can have moved
		p.quietAt, p.quietSince = map[string]map[*node]bool{}, heard
	}
	if quiet, ok := p.quietAt[d.ID]; ok {
		return quiet, nil
	}

	carrier := object
	if release, ok := strings.CutPrefix(object, "HelmRelease/"); ok {
		carrier = ""
		if by := s.carriers[release]; by != "" {
			carrier = "Kustomization/" + by
		}
	}
	fetched := false // it hears nothing of commits that change nothing
	for _, a := range slices.Backward(s.rows) {
		if carrier != "" && a.Object == carrier {
			fetched = a.Fetched
			break
		}
	}

	quiet, by := map[*node]bool{}, map[*node]string{}
	var got arrived
	arrive := func(ref string) []*node {
		h := l.holds(ref)
		news := got.missing(l, h)
		got.add(h)
		return news
	}
	broken := false
	var waiting []store.Applied // what others got, until that says something about this one
	settle := func(until time.Time) {
		for len(waiting) > 0 && !waiting[0].TS.Add(settling).After(until) {
			for _, n := range arrive(waiting[0].Ref) {
				quiet[n], by[n] = true, waiting[0].Object
			}
			waiting = waiting[1:]
		}
	}
	for _, a := range s.rows {
		if !broken {
			settle(a.TS)
		}
		own := a.Object == object || a.Object == carrier
		changed := a.Kind.Deploys() && (a.Service == d.Service || slices.ContainsFunc(a.Changes, func(c string) bool { return strings.HasPrefix(c, object+" ") }))
		if own {
			broken = a.Status.Broken()
		}
		switch {
		case changed:
			arrive(a.Ref)
			// Others can have been faster with the commit that it is about.
			if n := l.commits[short(a.Ref)]; n != nil && by[n] != a.Object {
				delete(quiet, n)
			}
		case a.Status != model.StatusSucceeded:
		case own:
			for _, n := range arrive(a.Ref) {
				quiet[n], by[n] = true, a.Object
			}
		case fetched:
			waiting = append(waiting, a)
		}
	}
	if !broken {
		until := p.in.At
		if until.IsZero() {
			until = p.in.Now
		}
		settle(until)
	}
	p.quietAt[d.ID] = quiet
	return quiet, nil
}

// envs are the environments whose files a commit changed, nil if it is known or possible that
// it changed others as well.
func (n *node) envs() set {
	if n == nil {
		return nil
	}
	if n.places != nil {
		return *n.places
	}
	var envs set
	for _, e := range n.told {
		if !normalize.AllPlaced(e.Facts) {
			continue
		}
		envs = set{}
		for _, p := range e.Everywhere() {
			if p.Env != "" {
				envs.add(p.Env)
			}
		}
	}
	n.places = &envs
	return envs
}

// notFor reports whether a commit is known to be about other environments only. deployed are
// those that there are: another name can be what the rules call any of them.
func (n *node) notFor(env string, deployed set) bool {
	envs := n.envs()
	return envs != nil && !envs[env] && !slices.ContainsFunc(envs.sorted(), func(e string) bool { return !deployed[e] })
}

// onlyFor returns the environments that a commit is about, if it is known to be about no
// others.
func (j *journey) onlyFor(commit string, deployed set) set {
	n := j.from.line.commits[commit]
	if !j.arrivesApplied(commit) || !n.notFor("", deployed) {
		return nil
	}
	return n.envs()
}

// deployedEnvs are the environments that something was ever deployed to.
func deployedEnvs(ctx context.Context, st *store.Store) (set, error) {
	envs, err := st.DeployedEnvs(ctx)
	out := set{}
	for _, e := range envs {
		out.add(e)
	}
	return out, err
}

// elsewhere tells which commits of the manifests are no difference between two deploys: they
// changed nothing where one of them went, or are for other environments than the one that
// hasn't got them.
func (p *pending) elsewhere(a, b model.Event, lacks string) (func(*node) bool, error) {
	quietA, err := p.quiet(a)
	if err != nil {
		return nil, err
	}
	quietB, err := p.quiet(b)
	if err != nil {
		return nil, err
	}
	if p.envs == nil {
		if p.envs, err = deployedEnvs(p.ctx, p.st); err != nil {
			return nil, err
		}
	}
	return func(n *node) bool { return quietA[n] || quietB[n] || n.notFor(lacks, p.envs) }, nil
}

// alike reports whether nothing is known to lie between the manifests of two deploys. That
// some of it is deleted by now makes no difference of what was none.
func (p *pending) alike(a, b model.Event, between *PendingService) bool {
	_, basis := p.img.same(a, b)
	return basis == BasisManifests && (between.Complete || between.cut) && between.Total+between.OtherCommits == 0
}

// same is images.same for whoever shows environments next to each other. They are mostly on
// different commits of the manifests, because each has the one that last changed something
// there.
func (p *pending) same(a, b model.Event) (same bool, basis string, err error) {
	same, basis = p.img.same(a, b)
	if same || basis != BasisManifests || !manifestsOnly(a) || !manifestsOnly(b) {
		return same, basis, nil
	}
	to, from, err := p.commitsOf(a, b, true)
	if err != nil {
		return false, basis, err
	}
	s, err := p.step(a, to, b, from, true)
	return err == nil && p.alike(a, b, &s), basis, err
}
