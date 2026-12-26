package query

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
)

// aliasSample is how many of a repo's latest builds and merges tell what the rules call
// it.
const aliasSample = 20

// inRepos are the kinds of events that name a repo and its service.
var inRepos = []model.Kind{model.KindBuild, model.KindMerge, model.KindPush}

// Aliases finds the services that are deployed under one name while their repo's builds
// and merges have another, which keeps wtc from telling that they belong together. The
// commits of the deploys lead to the repo. It counts only where one name stands against
// one: a repo can also hold the manifests of many services.
//
// The names in the repo are those that the rules give today, whatever is stored.
func Aliases(ctx context.Context, st *store.Store, tags *normalize.TagResolver, engine *normalize.Engine, previews model.Previews) ([]store.Alias, error) {
	grid, err := st.Matrix(ctx, nil, time.Time{}, store.AggScope{}, previews)
	if err != nil {
		return nil, err
	}
	var deploys []model.Event
	deployed := set{}
	for _, row := range grid.Services {
		deployed.add(row.Service)
		for _, cell := range row.Cells {
			deploys = append(deploys, cell.Deploys...)
		}
	}
	repos, err := reposOf(ctx, st, tags, deploys)
	if err != nil {
		return nil, err
	}

	var out []store.Alias
	for repo, r := range repos {
		if len(r.services) != 1 {
			continue
		}
		a := store.Alias{Service: r.services.sorted()[0], Repo: repo}
		if r.names[a.Service] {
			continue
		}
		called := set{}
		events, err := inReposOnly(ctx, st, store.Filter{Repos: []string{repo}})
		if err != nil {
			return nil, err
		}
		for _, e := range events {
			names, err := engine.Services(e)
			if err != nil {
				return nil, err
			}
			for _, name := range names {
				called.add(name)
			}
			a.Source = cmp.Or(a.Source, string(e.Source))
		}
		if len(called) != 1 {
			continue
		}
		a.Called = called.sorted()[0]
		if deployed[a.Called] || forEnv(a, deploys) {
			continue
		}
		// Another repo that builds it is its own. One that only merges can be the one with
		// the manifests, as long as deploys come from there.
		if events, err = inReposOnly(ctx, st, store.Filter{Services: []string{a.Service}}); err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(events, func(e model.Event) bool {
			return e.Repo != repo && (e.Kind == model.KindBuild || repos[e.Repo] == nil)
		}) {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b store.Alias) int {
		return cmp.Or(cmp.Compare(a.Service, b.Service), cmp.Compare(a.Repo, b.Repo))
	})
	return out, nil
}

func inReposOnly(ctx context.Context, st *store.Store, f store.Filter) ([]model.Event, error) {
	for _, kind := range inRepos {
		f.Kinds = append(f.Kinds, string(kind))
	}
	f.Limit = aliasSample
	events, _, err := st.ListEvents(ctx, f)
	return events, err
}

// deployedFrom is what the commits of deploys tell about a repo.
type deployedFrom struct {
	services set // that were deployed from it
	names    set // that these commits' own events are filed under
}

// reposOf follows the commits of deploys to their repos: that of the manifests, and
// that of the image.
func reposOf(ctx context.Context, st *store.Store, tags *normalize.TagResolver, deploys []model.Event) (map[string]*deployedFrom, error) {
	img, err := imagesFor(ctx, st, deploys, time.Time{})
	if err != nil {
		return nil, err
	}
	services := map[string]set{} // by short sha
	for _, d := range deploys {
		for _, sha := range []string{d.Ref, img.appSha(tags, d)} {
			if !hexRef.MatchString(sha) {
				continue
			}
			if services[short(sha)] == nil {
				services[short(sha)] = set{}
			}
			services[short(sha)].add(d.Service)
		}
	}
	commits := set{}
	for sha := range services {
		commits.add(sha)
	}
	events, err := st.EventsByShortRefs(ctx, commits.sorted(), inRepos)
	if err != nil {
		return nil, err
	}
	out := map[string]*deployedFrom{}
	for _, e := range events {
		if e.Repo == "" {
			continue
		}
		r := out[e.Repo]
		if r == nil {
			r = &deployedFrom{set{}, set{}}
			out[e.Repo] = r
		}
		r.names.add(e.Service)
		for service := range services[short(e.Ref)] {
			r.services.add(service)
		}
	}
	return out, nil
}

// forEnv reports whether the deployed name is only the repo's with an environment
// added, so that every environment has another.
func forEnv(a store.Alias, deploys []model.Event) bool {
	before, after, ok := strings.Cut(a.Service, a.Called)
	return ok && slices.ContainsFunc(deploys, func(d model.Event) bool {
		return d.Service == a.Service && strings.Contains(before+after, d.Env)
	})
}
