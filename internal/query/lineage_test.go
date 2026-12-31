package query

import (
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// commits learns of them by hand, without a ledger.
type commits struct{ *origins }

func newCommits(t *testing.T, tags ...model.GitTag) commits {
	resolver := defaultTags(t).With(normalize.NewReleases(tags, func(model.GitTag) string { return "" }))
	return commits{newOrigins(resolver, nil)}
}

func (c commits) add(kind model.Kind, sha, title string, hours float64, muts ...func(*model.Event)) {
	e := model.Event{
		ID: string(kind) + title + sha, TS: pnow.Add(-time.Duration(hours * float64(time.Hour))), Kind: kind, Status: model.StatusSucceeded,
		Repo: "acme/api", Ref: sha40(sha), Title: title,
	}
	for _, m := range muts {
		m(&e)
	}
	c.learn(e)
}

// in lists which of the commits are in a version.
func (c commits) in(version string, shas ...string) (out []string) {
	for _, sha := range shas {
		if c.line.within(sha, version) {
			out = append(out, sha)
		}
	}
	return out
}

func TestWhatAVersionHolds(t *testing.T) {
	const push, build = model.KindPush, model.KindBuild
	c := newCommits(t)
	c.add(push, "aaa0001", "first", 100, after("aaa0000"))
	c.add(push, "aaa0002", "second", 90, after("aaa0001"))
	c.add(push, "aaa0003", "third", 80, after("aaa0002"))
	all := []string{"aaa0001", "aaa0002", "aaa0003", "bbb0001", "bbb0002", "ccc0001", "ddd0001"}

	// A branch that begins at the latest commit, and one that took in a later one.
	c.add(push, "bbb0001", "on a branch", 70, after("aaa0003"), otherBranch)
	c.add(push, "bbb0002", "merge main into the branch", 60, after("aaa0001", "aaa0002"), otherBranch)
	// Nobody has told of this one, and it was built on some branch.
	c.add(build, "ccc0001", "CI #1", 50)
	c.add(push, "ddd0001", "after an unknown one", 40, after("ccc0001"), otherBranch)
	for version, want := range map[string][]string{
		"aaa0002": {"aaa0001", "aaa0002"},
		"aaa0003": {"aaa0001", "aaa0002", "aaa0003"},
		"bbb0001": {"aaa0001", "aaa0002", "aaa0003", "bbb0001"},
		"bbb0002": {"aaa0001", "aaa0002", "bbb0002"},
		"ccc0001": {"ccc0001"},
		"ddd0001": {"ddd0001"},
		"eee0001": nil, // unknown
	} {
		if got := c.in(version, all...); !slices.Equal(got, want) {
			t.Errorf("%s holds %q, want %q", version, got, want)
		}
	}

	for _, l := range []struct {
		sha, of string
		want    bool
	}{
		{"aaa0003", "aaa0002", true}, {"aaa0002", "aaa0003", false}, {"aaa0003", "bbb0002", true},
		{"aaa0003", "ccc0001", false}, {"ccc0001", "aaa0003", false}, {"eee0001", "aaa0003", false}, // nobody knows
	} {
		if got := c.line.lacks(l.sha, l.of); got != l.want {
			t.Errorf("%s is known not to be in %s: %v", l.sha, l.of, got)
		}
	}
}

// Where nobody knows what came before a commit, the older ones did, but not one that was
// pushed meanwhile.
func TestWhatAVersionHoldsWithoutParents(t *testing.T) {
	c := newCommits(t)
	c.add(model.KindMerge, "aaa0001", "PR #1 merged: first", 100)
	c.add(model.KindMerge, "aaa0002", "PR #2 merged: second", 60)
	c.add(model.KindPush, "bbb0001", "who knows where", 50)
	c.add(model.KindPush, "aaa0003", "third", 40, after("aaa0002"))
	if got := c.in("aaa0003", "aaa0001", "aaa0002", "bbb0001"); !slices.Equal(got, []string{"aaa0001", "aaa0002"}) {
		t.Errorf("aaa0003 holds %q", got)
	}
}

// What came with a merge is part of it, unless only its build is known.
func TestWhatAMergeBrings(t *testing.T) {
	c := newCommits(t)
	c.add(model.KindPush, "aaa0001", "first", 100, after("aaa0000"))
	c.add(model.KindPush, "bbb0001", "wip", 90, after("aaa0001"))
	c.add(model.KindBuild, "bbb0002", "CI #2 success (menu)", 80)
	c.add(model.KindPush, "ccc0001", "Merge pull request #7", 70, after("aaa0001", "bbb0002"))
	c.add(model.KindPush, "ccc0002", "Merge branch 'fix'", 60, after("ccc0001", "bbb0001"))
	var brought []string
	for _, n := range c.line.of("acme/api").came[c.line.commits["ccc0002"].pos] {
		brought = append(brought, n.sha)
	}
	if !slices.Equal(brought, []string{"bbb0001", "ccc0002"}) || c.line.commits["bbb0002"].pos >= 0 {
		t.Errorf("brought %q, and bbb0002 is at %d", brought, c.line.commits["bbb0002"].pos)
	}
	// It wasn't a pull request, so its commits speak for themselves.
	if c.noChange("bbb0001") {
		t.Error("a commit of a merged branch is no change")
	}
	c.add(model.KindMerge, "ccc0002", "PR #8 merged: fix", 60)
	if !c.noChange("bbb0001") || c.noChange("ccc0002") {
		t.Error("a pull request is one change")
	}
}

func TestNoChangeOfItsOwn(t *testing.T) {
	c := newCommits(t, model.GitTag{Repo: "acme/api", Name: "v1.2.0", Commit: sha40("aaa0002")})
	c.add(model.KindPush, "aaa0002", "bump: version 1.1.0 → 1.2.0", 50, after("aaa0001"))
	if c.noChange("aaa0002") {
		t.Error("a release that nothing is known in is the best there is")
	}
	c.add(model.KindPush, "aaa0001", "list orders", 60, after("aaa0000"))
	if !c.noChange("aaa0002") {
		t.Error("a release of a change is none itself")
	}

	c.add(model.KindPush, "bbb0001", "docs [skip ci]", 40)
	c.add(model.KindPush, "bbb0002", "hurry [skip ci]", 39)
	c.add(model.KindPush, "bbb0003", "built [skip ci]", 38)
	c.itself.add("bbb0002")
	c.add(model.KindBuild, "bbb0003", "CI #3", 37)
	for sha, want := range map[string]bool{"bbb0001": true, "bbb0002": false, "bbb0003": false} {
		if got := c.noChange(sha); got != want {
			t.Errorf("%s is no change: %v", sha, got)
		}
	}
}

func TestOnlyManifests(t *testing.T) {
	c := newCommits(t)
	const dir = "infrastructure/flux/prod/"
	c.add(model.KindMerge, "aaa0001", "more memory", 50, touching(dir+"values.yaml"))
	c.add(model.KindMerge, "aaa0002", "large", 49, func(e *model.Event) {
		e.Facts = normalize.EncodeFactsRecord(normalize.Facts{Paths: []string{dir + "values.yaml"}, PathsTruncated: true}, nil)
	})
	only := func(sha string) bool { return c.onlyManifests(c.line.commits[sha]) }
	if only("aaa0001") {
		t.Error("nobody knows where the manifests are")
	}
	c.add(model.KindMerge, "bbb0001", "promote", 40, func(e *model.Event) {
		e.Payload = `{"image_bumps":[{"file":"` + dir + `helmrelease.yaml","old":"1.0.0","new":"1.1.0"}]}`
	})
	if !only("aaa0001") {
		t.Error("the file lies next to where the image is set")
	}
	if only("aaa0002") {
		t.Error("not all of its files are known")
	}
}

func otherBranch(e *model.Event) {
	f, _, err := normalize.DecodeFactsRecord(e.Facts)
	if err != nil {
		panic(err)
	}
	f.OtherBranch = true
	e.Facts = normalize.EncodeFactsRecord(f, nil)
}
