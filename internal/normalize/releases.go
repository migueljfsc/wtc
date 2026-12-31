package normalize

import (
	"regexp"
	"slices"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
)

// Releases find the commit of an image version such as 1.4.2, which holds none: somebody
// gave the commit a git tag with that name.
type Releases struct {
	byVersion map[string][]release
	versions  map[string][]string // by the start of the commit
}

type release struct {
	repo    string
	service string // as the repo's events are filed
	prefix  string // what the tag has before the version, "auth" in auth-v1.4.2
	commit  string
}

// shaKey is how much of a commit is compared: tags hold the short form.
const shaKey = 7

// versioned splits "v1.4.2", "auth-v1.4.2", "mail/v1.4.2" and "@acme/cron@1.4.2".
var versioned = regexp.MustCompile(`^(?:(.+?)[-/@_])??v?(\d.*)$`)

func splitVersion(tag string) (prefix, version string) {
	m := versioned.FindStringSubmatch(tag)
	if m == nil {
		return "", "" // a name like "nightly" moves on
	}
	return m[1][strings.LastIndex(m[1], "/")+1:], m[2]
}

// NewReleases takes the git tags of all repos. service says how the events of a tag's repo
// are filed.
func NewReleases(tags []model.GitTag, service func(model.GitTag) string) *Releases {
	r := &Releases{byVersion: map[string][]release{}, versions: map[string][]string{}}
	services := map[string]string{}
	for _, t := range tags {
		prefix, version := splitVersion(t.Name)
		if version == "" || len(t.Commit) < shaKey {
			continue
		}
		name, ok := services[t.Repo]
		if !ok {
			name = service(t)
			services[t.Repo] = name
		}
		r.byVersion[version] = append(r.byVersion[version], release{t.Repo, name, prefix, t.Commit})
		r.versions[t.Commit[:shaKey]] = append(r.versions[t.Commit[:shaKey]], version)
	}
	return r
}

// With returns a resolver that knows the releases as well.
func (r *TagResolver) With(releases *Releases) *TagResolver {
	return &TagResolver{patterns: r.patterns, releases: releases}
}

// Commit is Resolve for the image of a service, whose version can also be a git tag of the
// repo that it comes from. That is the repo with the name of the service or the image, or
// the one whose events are filed under the service. Otherwise the git tag has to name the
// service.
func (r *TagResolver) Commit(image, service string) string {
	if sha := r.Resolve(image); sha != "" || r.releases == nil {
		return sha
	}
	image, _, _ = strings.Cut(image, "@sha256:")
	prefix, version := splitVersion(tagOf(image))
	if version == "" {
		return ""
	}
	names := []string{service, prefix}
	if name, _, ok := strings.Cut(repoName(image), ":"); ok || strings.Contains(image, "/") {
		names = append(names, name)
	}
	named := func(name string) bool { return name != "" && slices.Contains(names, name) }

	var own, others []string
	for _, c := range r.releases.byVersion[version] {
		switch {
		case named(c.prefix):
			if named(repoName(c.repo)) || c.service != "" && c.service == service {
				own = append(own, c.commit)
			} else {
				others = append(others, c.commit)
			}
		case c.prefix != "" && c.prefix != "release" && c.prefix != "version": // of another service
		case named(repoName(c.repo)), c.service != "" && c.service == service:
			own = append(own, c.commit)
		}
	}
	for _, found := range [][]string{own, others} {
		switch commits := slices.Compact(slices.Sorted(slices.Values(found))); len(commits) {
		case 0:
		case 1:
			return commits[0]
		default:
			return "" // any of them could be meant
		}
	}
	return ""
}

func repoName(repo string) string { return repo[strings.LastIndex(repo, "/")+1:] }

// Versions are the ones that git tags gave to a commit.
func (r *TagResolver) Versions(commit string) []string {
	if r.releases == nil || len(commit) < shaKey {
		return nil
	}
	return r.releases.versions[commit[:shaKey]]
}

// Named are the commits that have a version, by where they are: "acme/api", or
// "acme/shop auth" for a part of a repo.
func (r *TagResolver) Named(version string) map[string]string {
	prefix, version := splitVersion(version)
	out := map[string]string{}
	if r.releases == nil || version == "" {
		return out
	}
	for _, c := range r.releases.byVersion[version] {
		if prefix == "" || prefix == c.prefix {
			out[strings.TrimSpace(c.repo+" "+c.prefix)] = c.commit
		}
	}
	return out
}
