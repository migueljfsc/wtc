package query

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// gitChart is what Flux reports of a HelmRelease whose chart comes from git: every
// commit to the chart's repo is an upgrade. cause is the commit that the deploy is about,
// the chart's or that of the manifests.
func gitChart(chart, manifests, cause string) func(*model.Event) {
	return func(e *model.Event) {
		short := sha40(chart)[:12]
		e.Artifact, e.Ref = e.Service+"@1.0.0+"+short, sha40(cause)
		e.Payload = `{"chart_commit":"` + short + `"}`
		if cause == chart {
			e.Ref = short
			if manifests != "" {
				e.Payload = `{"chart_commit":"` + short + `","manifests_commit":"` + sha40(manifests) + `"}`
			}
		}
		e.DedupKey += chart + cause
	}
}

// charted is a service whose chart is in its own repo, and whose image tags are set in
// the HelmRelease of a platform repo.
func charted(t *testing.T) overlays {
	t.Helper()
	o := overlays{newHistory(t)}
	o.pr("1", "Base", "ana", "aaaaaaa", 40)
	o.put("platform 1", 30, model.KindMerge, func(e *model.Event) {
		e.Repo, e.Ref, e.Service, e.Env = "acme/platform", sha40("d1d1d1d"), "api", "prod"
		e.Payload = `{"image_bumps":[{"file":"apps/api.yaml","old":"1-0000000","new":"2-aaaaaaa"}]}`
	})
	o.deploy("api", "prod", "x", 29, gitChart("aaaaaaa", "d1d1d1d", "d1d1d1d"))
	return o
}

func TestWhereIsAChartFromGit(t *testing.T) {
	where := func(o overlays, ref string) *WhereReport {
		t.Helper()
		r, err := Where(t.Context(), o.st, resolver(t), ref, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	envs := func(r *WhereReport) string {
		var out []string
		for _, e := range r.Envs {
			out = append(out, e.Env+" "+e.Applied.Ref[:7])
		}
		return strings.Join(out, ", ")
	}

	// No image is known, so the chart is what there is to say.
	o := overlays{newHistory(t)}
	o.pr("1", "Limits", "ana", "c1c1c1c", 10)
	o.pr("2", "Probes", "ana", "c2c2c2c", 8)
	o.commit("d1d1d1d", 12)
	o.commit("d2d2d2d", 6)
	o.deploy("api", "prod", "x", 11, gitChart("c0c0c0c", "d1d1d1d", "d1d1d1d"))
	o.deploy("api", "prod", "x", 9, gitChart("c1c1c1c", "d1d1d1d", "c1c1c1c"))
	o.deploy("api", "prod", "x", 7, gitChart("c2c2c2c", "d1d1d1d", "c2c2c2c"))
	o.deploy("api", "prod", "x", 5, gitChart("c2c2c2c", "", "d2d2d2d")) // other values
	for ref, want := range map[string]string{
		"c1c1c1c":        "prod c1c1c1c",
		sha40("c1c1c1c"): "prod c1c1c1c",
		sha40("c2c2c2c"): "prod c2c2c2c", // other values came later
		sha40("d1d1d1d"): "prod d1d1d1d",
		sha40("d2d2d2d"): "prod d2d2d2d",
	} {
		if got := envs(where(o, ref)); got != want {
			t.Errorf("%s: %q, want %q", ref, got, want)
		}
	}
	r := where(o, sha40("c2c2c2c"))
	if e := r.Envs[0]; e.Replaced != nil || e.Intent == nil || !strings.Contains(e.Intent.Title, "Probes") || !slices.Equal(e.Unknown, []string{"it has this commit's chart; which image it runs is unknown"}) {
		t.Errorf("%+v", e)
	}

	// One repo has the chart and the release.
	o = overlays{newHistory(t)}
	o.commit("d1d1d1d", 9)
	o.deploy("api", "prod", "x", 8, gitChart("d1d1d1d", "", "d1d1d1d"), func(e *model.Event) { e.Ref = sha40("d1d1d1d") })
	if e := where(o, sha40("d1d1d1d")).Envs[0]; !slices.Equal(e.Unknown, []string{"it has this commit's manifests; which image it runs is unknown"}) {
		t.Errorf("%+v", e)
	}

	// The commit is there in the chart, but not in the image.
	o = charted(t)
	o.pr("2", "Probes and code", "ana", "bbbbbbb", 20)
	o.deploy("api", "prod", "x", 19, gitChart("bbbbbbb", "d1d1d1d", "bbbbbbb"))
	if r := where(o, sha40("bbbbbbb")); len(r.Envs) != 0 || !slices.Contains(r.Notes, "prod has the chart of this commit, but runs the image 2-aaaaaaa") {
		t.Errorf("%s, notes %q", envs(r), r.Notes)
	}
	if got := envs(where(o, "aaaaaaa")); got != "prod d1d1d1d" {
		t.Errorf("the image still is this commit's: %q", got)
	}
}

func TestImageNextToAChartFromGit(t *testing.T) {
	version := func(o overlays) string {
		t.Helper()
		o.age()
		m, err := VersionMatrix(t.Context(), o.st, o.resolver(), []string{"prod"}, time.Time{}, store.AggScope{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return m.Services[0].Cells["prod"].Tag
	}
	tagged := func(o overlays, repo, sha string, hours float64, from, to string, muts ...func(*model.Event)) {
		o.put("tag "+to, hours, model.KindMerge, func(e *model.Event) {
			e.Repo, e.Ref, e.Service, e.Env = repo, sha40(sha), "api", "prod"
			e.Payload = `{"image_bumps":[{"file":"values.yaml","old":"` + from + `","new":"` + to + `"}]}`
			for _, m := range muts {
				m(e)
			}
		})
	}

	o := charted(t)
	o.pr("2", "Probes", "ana", "bbbbbbb", 20)
	o.deploy("api", "prod", "x", 19, gitChart("bbbbbbb", "d1d1d1d", "bbbbbbb"))
	if got := version(o); got != "2-aaaaaaa" {
		t.Errorf("another chart: %q", got)
	}

	// The next tag is merged, but Flux doesn't get to apply it.
	tagged(o, "acme/platform", "d2d2d2d", 18, "2-aaaaaaa", "3-bbbbbbb")
	o.pr("3", "Limits", "ana", "ccccccc", 10)
	o.deploy("api", "prod", "x", 9, gitChart("ccccccc", "d1d1d1d", "ccccccc"))
	if got := version(o); got != "2-aaaaaaa" {
		t.Errorf("not applied yet: %q", got)
	}

	// The chart's own values set the tag.
	o = charted(t)
	tagged(o, "acme/api", "eeeeeee", 8, "2-aaaaaaa", "4-ccccccc")
	o.deploy("api", "prod", "x", 7, gitChart("eeeeeee", "d1d1d1d", "eeeeeee"))
	if got := version(o); got != "4-ccccccc" {
		t.Errorf("set in the chart: %q", got)
	}

	// Nobody knows which service this tag is for, but it is in the chart's repo.
	tagged(o, "acme/api", "fffffff", 6, "4-ccccccc", "5-ddddddd", func(e *model.Event) { e.Service = "" })
	o.deploy("api", "prod", "x", 5, gitChart("fffffff", "d1d1d1d", "fffffff"))
	if got := version(o); got != "" {
		t.Errorf("perhaps set in the chart: %q", got)
	}

	// And in one repo with the manifests.
	o = overlays{newHistory(t)}
	tagged(o, "acme/platform", "d1d1d1d", 10, "1-0000000", "2-aaaaaaa")
	o.deploy("api", "prod", "x", 9, gitChart("d1d1d1d", "d1d1d1d", "d1d1d1d"))
	tagged(o, "acme/platform", "d2d2d2d", 8, "2-aaaaaaa", "3-bbbbbbb")
	o.deploy("api", "prod", "x", 7, gitChart("d2d2d2d", "d1d1d1d", "d2d2d2d"))
	if got := version(o); got != "3-bbbbbbb" {
		t.Errorf("one repo: %q", got)
	}
	tagged(o, "acme/platform", "d3d3d3d", 6, "3-bbbbbbb", "4-ccccccc")
	o.deploy("api", "prod", "x", 5, gitChart("d2d2d2d", "", "d3d3d3d"))
	if got := version(o); got != "4-ccccccc" {
		t.Errorf("one repo, the chart is slower: %q", got)
	}
}

func TestCompareChartsFromGit(t *testing.T) {
	row := func(o overlays) DiffRow {
		t.Helper()
		o.age()
		r, err := Diff(t.Context(), o.st, o.resolver(), "staging", "prod", time.Time{}, store.AggScope{})
		if err != nil || len(r.Rows) != 1 {
			t.Fatalf("%+v, %v", r, err)
		}
		return r.Rows[0]
	}
	history := func() overlays {
		o := overlays{newHistory(t)}
		o.pr("1", "Limits", "ana", "c1c1c1c", 20)
		o.pr("2", "Probes", "ana", "c2c2c2c", 10)
		return o
	}

	// Nothing but the chart's commit tells them apart.
	o := history()
	o.deploy("api", "prod", "x", 19, gitChart("c1c1c1c", "", "c1c1c1c"))
	o.deploy("api", "staging", "x", 9, gitChart("c2c2c2c", "", "c2c2c2c"))
	if d := row(o); d.InSync || d.Unsure() || d.Basis != BasisChart || d.A != "api@1.0.0+c2c2c2c00000" || d.B != "api@1.0.0+c1c1c1c00000" {
		t.Errorf("another commit: %+v", d)
	}
	if s := o.only(); !slices.Equal(numbers(s), []string{"#2"}) || !slices.Equal(s.Notes, []string{"these are the changes to the chart, the images aren't known"}) {
		t.Errorf("%+v", s)
	}

	// Staging got other values since, which are in another repo.
	o.put("platform", 6, model.KindMerge, func(e *model.Event) { e.Repo, e.Ref = "acme/platform", sha40("d2d2d2d") })
	o.deploy("api", "staging", "x", 5, gitChart("c2c2c2c", "", "d2d2d2d"))
	if s := o.only(); !slices.Equal(numbers(s), []string{"#2"}) {
		t.Errorf("%+v", s)
	}

	// The chart is the same, whatever the last deploy was about.
	o.deploy("api", "prod", "x", 4, gitChart("c2c2c2c", "", "c2c2c2c"))
	if d := row(o); !d.InSync || !d.Unsure() || d.Basis != BasisChart {
		t.Errorf("the same chart: %+v", d)
	}

	// Where the images are known they decide, as they do with manifests.
	o = oneChart(t, true)
	o.bump("4444ddd", "api", "prod", 5, prodFile+"=sha-aaaaaaa>sha-ccccccc")
	o.commit("c1c1c1c", 4.5)
	o.deploy("api", "prod", "x", 4, gitChart("4444ddd", "4444ddd", "4444ddd"))
	o.deploy("api", "staging", "x", 3, gitChart("c1c1c1c", "3333ccc", "c1c1c1c"))
	if d := row(o); !d.InSync || d.Basis != BasisImage || d.A != "sha-ccccccc" || d.AChart != "1.0.0" || d.BChart != "1.0.0" {
		t.Errorf("the same image: %+v", d)
	}
	m, err := VersionMatrix(t.Context(), o.st, o.resolver(), []string{"staging", "prod"}, time.Time{}, store.AggScope{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for env, c := range m.Services[0].Cells {
		if c.Tag != "sha-ccccccc" || c.Chart != "1.0.0" {
			t.Errorf("%s: %+v", env, c)
		}
	}
}

// A commit to the chart's repo is no new version of the service, but `wtc show` says
// what it was.
func TestDeploysOfAChartFromGit(t *testing.T) {
	o := charted(t)
	o.pr("2", "Probes", "ana", "bbbbbbb", 20)
	o.deploy("api", "prod", "x", 19, gitChart("bbbbbbb", "d1d1d1d", "bbbbbbb"))
	r, err := DORA(t.Context(), o.st, resolver(t), DORAInput{Since: pnow.Add(-35 * time.Hour), Until: pnow})
	if err != nil {
		t.Fatal(err)
	}
	if m := r.Overall; m.Deploys != 1 || m.Unchanged != 1 {
		t.Errorf("%d deploys, %d unchanged", m.Deploys, m.Unchanged)
	}

	events, _, err := o.st.ListEvents(t.Context(), store.Filter{Kinds: []string{"deploy"}, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	e, err := AboutEvent(t.Context(), o.st, resolver(t), nil, events[0])
	if err != nil {
		t.Fatal(err)
	}
	if b := e.Brought; b == nil || !slices.Equal(numbers(*b), []string{"#2"}) || !slices.Contains(b.Notes, "only the chart changes, the image is 2-aaaaaaa in both") {
		t.Errorf("%+v", b)
	}
	if got := labelOf(events[0]); got != "api@1.0.0+bbbbbbb00000" {
		t.Errorf("label %q", got)
	}
	if e.Previous.Payload != "" {
		t.Errorf("nobody needs %s", e.Previous.Payload)
	}
}

func TestWhatAChartFromGitBrought(t *testing.T) {
	brought := func(o overlays) *PendingService {
		t.Helper()
		events, _, err := o.st.ListEvents(t.Context(), store.Filter{Kinds: []string{"deploy"}, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		e, err := AboutEvent(t.Context(), o.st, resolver(t), nil, events[0])
		if err != nil {
			t.Fatal(err)
		}
		return e.Brought
	}

	// The chart's own values set another tag, and the release is the same.
	o := charted(t)
	o.pr("2", "Retries", "ana", "bbbbbbb", 20)
	o.put("tag", 18, model.KindMerge, func(e *model.Event) {
		e.Ref, e.Service, e.Env, e.Title = sha40("eeeeeee"), "api", "prod", "PR #3 merged: Release"
		e.Payload = `{"image_bumps":[{"file":"chart/values.yaml","old":"2-aaaaaaa","new":"3-bbbbbbb"}]}`
	})
	o.deploy("api", "prod", "x", 17, gitChart("eeeeeee", "d1d1d1d", "eeeeeee"))
	if b := brought(o); b.Current != "2-aaaaaaa" || b.Next != "3-bbbbbbb" || !slices.Equal(numbers(*b), []string{"#2"}) {
		t.Errorf("another image: %+v", b)
	}

	// A change to the chart that the release overtook.
	for _, version := range []string{"1.0.0", "1.1.0"} {
		o := charted(t)
		o.bump("fffffff", "web", "prod", 45, "chart/web.yaml=1.0>1.1") // which tells where the manifests are
		o.pr("2", "Probes", "ana", "bbbbbbb", 35)
		o.pr("3", "Limits", "ana", "ccccccc", 20, touching("chart/values.yaml"))
		o.deploy("api", "prod", "x", 19, gitChart("ccccccc", "d1d1d1d", "ccccccc"), func(e *model.Event) { e.Artifact = "api@" + version + "+ccccccc00000" })
		if b := brought(o); !slices.Equal(numbers(*b), []string{"#3", "#2"}) || !b.Complete {
			t.Errorf("chart %s: %+v", version, b)
		}
	}

	// The next chart has another version, too.
	o.pr("4", "Limits", "ana", "ccccccc", 10)
	o.deploy("api", "prod", "x", 9, gitChart("ccccccc", "d1d1d1d", "ccccccc"), func(e *model.Event) { e.Artifact = "api@1.1.0+ccccccc00000" })
	if b := brought(o); b.Current != "api@1.0.0+eeeeeee00000" || b.Next != "api@1.1.0+ccccccc00000" || !slices.Equal(numbers(*b), []string{"#4"}) {
		t.Errorf("another version of the chart: %+v", b)
	}
}
