package query

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// chartAt is what Flux reports of a HelmRelease: the chart's version and, if its
// Kustomization was heard as well, the commit.
func chartAt(version, sha string) func(*model.Event) {
	return func(e *model.Event) {
		e.Artifact, e.Ref = e.Service+"@"+version, ""
		if sha != "" {
			e.Ref = sha40(sha)
		}
		e.DedupKey += version
	}
}

const stagingFile = "infrastructure/overlays/staging/release.yaml"

// oneChart is a service whose image tags are set in the values of one chart version.
// Staging got a new one, prod didn't. known says whether the commits are.
func oneChart(t *testing.T, known bool) overlays {
	t.Helper()
	o := overlays{newHistory(t)}
	at := func(sha string) func(*model.Event) {
		if !known {
			sha = ""
		}
		return chartAt("2.0.0", sha)
	}
	o.pr("6", "Base", "ana", "aaaaaaa", 40)
	o.pr("7", "Faster search", "ana", "ccccccc", 12)
	o.bump("1111aaa", "api", "staging", 30, stagingFile+"=sha-0000000>sha-aaaaaaa")
	o.bump("2222bbb", "api", "prod", 28, prodFile+"=sha-0000000>sha-aaaaaaa")
	o.deploy("api", "staging", "1111aaa", 29.9, at("1111aaa"))
	o.deploy("api", "prod", "2222bbb", 27.9, at("2222bbb"))
	o.bump("3333ccc", "api", "staging", 10, stagingFile+"=sha-aaaaaaa>sha-ccccccc")
	o.deploy("api", "staging", "3333ccc", 9, at("3333ccc"))
	return o
}

func TestDiffOfOneChart(t *testing.T) {
	row := func(o overlays) DiffRow {
		t.Helper()
		o.age()
		r, err := Diff(t.Context(), o.st, o.resolver(), "staging", "prod", time.Time{}, store.AggScope{})
		if err != nil || len(r.Rows) != 1 {
			t.Fatalf("%+v, %v", r, err)
		}
		return r.Rows[0]
	}
	if d := row(oneChart(t, true)); d.InSync || d.Basis != BasisImage || d.A != "sha-ccccccc" || d.B != "sha-aaaaaaa" || d.AChart != "2.0.0" || d.BChart != "2.0.0" {
		t.Errorf("commits known: %+v", d)
	}
	if d := row(oneChart(t, false)); d.InSync || d.Basis != BasisChart || d.A != "api@2.0.0" || d.B != "api@2.0.0" || d.DriftSeconds != nil {
		t.Errorf("commits unknown: %+v", d)
	}

	// One of them known.
	o := oneChart(t, false)
	o.deploy("api", "staging", "3333ccc", 8, chartAt("2.0.0", "3333ccc"))
	if d := row(o); d.InSync || d.Basis != BasisChart || d.A != "api@2.0.0" || d.B != "api@2.0.0" {
		t.Errorf("one commit known: %+v", d)
	}

	// The same image, another chart.
	o = oneChart(t, true)
	o.bump("4444ddd", "api", "prod", 5, prodFile+"=sha-aaaaaaa>sha-ccccccc")
	o.deploy("api", "prod", "4444ddd", 4, chartAt("2.1.0", "4444ddd"))
	if d := row(o); d.InSync || d.Basis != BasisImage || d.A != d.B || d.AChart != "2.0.0" || d.BChart != "2.1.0" {
		t.Errorf("other chart: %+v", d)
	}

	// Nobody ever set a tag for it, so the chart's version says it all.
	o = overlays{newHistory(t)}
	o.commit("aaa1111", 9)
	o.deploy("cert-manager", "staging", "x", 8, chartAt("1.15.0", "aaa1111"))
	o.deploy("cert-manager", "prod", "x", 7, chartAt("1.15.0", ""))
	if d := row(o); !d.InSync || d.Basis != BasisChart {
		t.Errorf("a chart of others: %+v", d)
	}
}

func TestPendingOfOneChart(t *testing.T) {
	r := oneChart(t, true).pending(store.AggScope{})
	if len(r.Services) != 1 || len(r.Same)+len(r.SameChart) != 0 {
		t.Fatalf("%+v", r)
	}
	if s := r.Services[0]; s.Current != "sha-aaaaaaa" || s.Next != "sha-ccccccc" || !slices.Equal(numbers(s), []string{"#7"}) || !s.Complete {
		t.Errorf("%+v", s)
	}

	r = oneChart(t, false).pending(store.AggScope{})
	if len(r.Services)+len(r.Same) != 0 || !slices.Equal(r.SameChart, []string{"api"}) {
		t.Errorf("images unknown: %+v", r)
	}
	if h := r.Headline(); h != "staging to prod: nothing to promote that wtc knows of" {
		t.Error(h)
	}
	if !strings.Contains(r.Markdown(), SameChartText+": api.") {
		t.Error(r.Markdown())
	}

	// Only the chart is to be promoted, and the pull request that changed it.
	o := oneChart(t, true)
	o.bump("4444ddd", "api", "prod", 7, prodFile+"=sha-aaaaaaa>sha-ccccccc")
	o.deploy("api", "prod", "4444ddd", 6, chartAt("2.0.0", "4444ddd"))
	o.pr("9", "Chart 2.1.0 in staging", "bob", "5555eee", 5, touching("infrastructure/overlays/prod/chart.yaml"))
	o.deploy("api", "staging", "5555eee", 4, chartAt("2.1.0", "5555eee"))
	s := o.only()
	if s.Current != "api@2.0.0" || s.Next != "api@2.1.0" || !slices.Equal(numbers(s), []string{"#9"}) {
		t.Errorf("other chart: %+v", s)
	}
	if !slices.ContainsFunc(s.Notes, func(n string) bool { return strings.Contains(n, "sha-ccccccc") }) {
		t.Errorf("notes %q", s.Notes)
	}

	// Both changed.
	o = oneChart(t, true)
	o.deploy("api", "staging", "3333ccc", 4, chartAt("2.1.0", "3333ccc"))
	if s := o.only(); s.Current != "sha-aaaaaaa" || s.Next != "sha-ccccccc" || !slices.Contains(s.Notes, "the chart changes as well, from 2.0.0 to 2.1.0") {
		t.Errorf("both: %+v", s)
	}
}

func TestWhereInOneChart(t *testing.T) {
	envs := func(o overlays, ref string) (string, []string) {
		t.Helper()
		r, err := Where(t.Context(), o.st, resolver(t), ref, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range r.Envs {
			out = append(out, e.Env)
			if len(e.Unknown) > 0 {
				t.Errorf("%s in %s: %q", ref, e.Env, e.Unknown)
			}
		}
		return strings.Join(out, " "), r.Notes
	}
	o := oneChart(t, true)
	for ref, want := range map[string]string{"sha-ccccccc": "staging", "ccccccc": "staging", "3333ccc": "staging", "aaaaaaa": "prod staging"} {
		if got, notes := envs(o, ref); got != want {
			t.Errorf("%s is in %q, want %q; %q", ref, got, want, notes)
		}
	}

	got, notes := envs(oneChart(t, false), "ccccccc")
	if got != "" || !slices.ContainsFunc(notes, func(n string) bool {
		return strings.Contains(n, "staging") && strings.Contains(n, "commit isn't known")
	}) {
		t.Errorf("commits unknown: in %q, %q", got, notes)
	}

	// The next commit came first, and has the promotion as well.
	o.bump("6666fff", "api", "prod", 3, prodFile+"=sha-aaaaaaa>sha-ccccccc")
	o.commit("7777aaa", 2.9)
	o.deploy("api", "prod", "7777aaa", 2.8, chartAt("2.0.0", "7777aaa"))
	if got, notes := envs(o, "ccccccc"); got != "prod staging" {
		t.Errorf("skipped: in %q, %q", got, notes)
	}
}

func TestOverdueInOneChart(t *testing.T) {
	for _, known := range []bool{true, false} {
		if items := oneChart(t, known).overdue(); len(items) != 0 {
			t.Errorf("known %v: %+v", known, items)
		}
	}

	// Merged, and Flux did other things with the release since.
	o := oneChart(t, true)
	o.bump("4444ddd", "api", "staging", 8, stagingFile+"=sha-ccccccc>sha-ddddddd")
	o.deploy("api", "staging", "3333ccc", 7, chartAt("2.0.0", "3333ccc"))
	expect(t, o.overdue(), "not_deployed api")

	// In staging for longer than it ever took, and prod doesn't say what it runs.
	o = overlays{newHistory(t)}
	o.bump("1111aaa", "api", "staging", 500, stagingFile+"=sha-0000000>sha-aaaaaaa")
	o.deploy("api", "staging", "1111aaa", 499, chartAt("2.0.0", "1111aaa"))
	o.deploy("api", "prod", "1111aaa", 498, chartAt("2.0.0", ""))
	expect(t, o.overdue())
	o.bump("2222bbb", "api", "prod", 496, prodFile+"=sha-0000001>sha-0000002")
	o.deploy("api", "prod", "2222bbb", 495, chartAt("2.0.0", "2222bbb"))
	expect(t, o.overdue(), "waiting api")

	// The image went along, the chart didn't.
	o = overlays{newHistory(t)}
	o.bump("1111aaa", "api", "staging", 500, stagingFile+"=sha-0000000>sha-aaaaaaa")
	o.bump("2222bbb", "api", "prod", 499, prodFile+"=sha-0000000>sha-aaaaaaa")
	o.deploy("api", "staging", "1111aaa", 498, chartAt("2.1.0", "1111aaa"))
	o.deploy("api", "prod", "2222bbb", 497, chartAt("2.0.0", "2222bbb"))
	items := o.overdue()
	expect(t, items, "waiting api")
	if items[0].What != "api@2.1.0 in staging, not in prod" {
		t.Error(items[0].What)
	}
}

func TestDORAOfOneChart(t *testing.T) {
	const ok, failed = model.StatusSucceeded, model.StatusFailed
	type step struct {
		chart, sha string
		status     model.Status
		at         float64
	}
	tagged := func(o overlays) {
		o.bump("aaa1111", "api", "prod", 9, prodFile+"=1.0>1.1")
		o.commit("bbb2222", 8)
		o.bump("ccc3333", "api", "prod", 7, prodFile+"=1.1>1.2")
	}
	for name, c := range map[string]struct {
		history                      func(overlays)
		steps                        []step
		deploys, failures, unchanged int
	}{
		"another image":       {tagged, []step{{"2.0.0", "aaa1111", ok, 4}, {"2.0.0", "ccc3333", ok, 3}}, 2, 0, 0},
		"only other values":   {tagged, []step{{"2.0.0", "aaa1111", ok, 4}, {"2.0.0", "bbb2222", ok, 3}}, 1, 0, 1},
		"another chart":       {tagged, []step{{"2.0.0", "aaa1111", ok, 4}, {"2.1.0", "bbb2222", ok, 3}}, 2, 0, 0},
		"it keeps failing":    {tagged, []step{{"2.0.0", "aaa1111", ok, 4}, {"2.0.0", "ccc3333", failed, 3}, {"2.0.0", "ccc3333", failed, 2.9}}, 2, 1, 1},
		"images unknown":      {func(overlays) {}, []step{{"2.0.0", "aaa1111", ok, 4}, {"2.0.0", "bbb2222", ok, 3}, {"2.0.0", "bbb2222", ok, 2}}, 2, 0, 1},
		"commits unknown too": {tagged, []step{{"2.0.0", "", ok, 4}, {"2.0.0", "", ok, 3}}, 2, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			o := overlays{newHistory(t)}
			c.history(o)
			for _, s := range c.steps {
				o.deploy("api", "prod", "x", s.at, chartAt(s.chart, s.sha), func(e *model.Event) { e.Status = s.status })
			}
			r, err := DORA(t.Context(), o.st, resolver(t), DORAInput{Since: pnow.Add(-5 * time.Hour), Until: pnow})
			if err != nil {
				t.Fatal(err)
			}
			if m := r.Overall; m.Deploys != c.deploys || m.Failures != c.failures || m.Unchanged != c.unchanged {
				t.Errorf("%d deploys, %d failures, %d unchanged; want %d, %d, %d", m.Deploys, m.Failures, m.Unchanged, c.deploys, c.failures, c.unchanged)
			}
		})
	}
}

func TestMatrixOfOneChart(t *testing.T) {
	m, err := VersionMatrix(t.Context(), oneChart(t, true).st, resolver(t), []string{"staging", "prod"}, time.Time{}, store.AggScope{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for env, want := range map[string]string{"staging": "sha-ccccccc", "prod": "sha-aaaaaaa"} {
		if c := m.Services[0].Cells[env]; c.Tag != want || c.Basis != BasisImage || c.Artifact != "api@2.0.0" {
			t.Errorf("%s: %+v", env, c)
		}
	}
}

// A page about one deploy says what it brought, and the way back.
func TestEventOfOneChart(t *testing.T) {
	o := oneChart(t, true)
	about := func(o overlays) *EventReport {
		t.Helper()
		events, _, err := o.st.ListEvents(t.Context(), store.Filter{Kinds: []string{"deploy"}, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		r, err := AboutEvent(t.Context(), o.st, resolver(t), nil, events[0])
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if b := about(o).Brought; b.Current != "sha-aaaaaaa" || b.Next != "sha-ccccccc" || !slices.Equal(numbers(*b), []string{"#7"}) {
		t.Errorf("%+v", b)
	}
	if b := about(oneChart(t, false)).Brought; b.Complete || slices.Contains(b.Notes, "the same version had worked there before") {
		t.Errorf("commits unknown: %+v", b)
	}

	o.deploy("api", "staging", "3333ccc", 2, chartAt("2.0.0", "3333ccc"), func(e *model.Event) { e.Status = model.StatusFailed })
	o.put("alert", 8.5, model.KindAlert, func(e *model.Event) { e.Source, e.Service, e.Env = model.SourceAlertmanager, "api", "staging" })
	alerts, _, err := o.st.ListEvents(t.Context(), store.Filter{Kinds: []string{"alert"}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := AlertCause(t.Context(), o.st, defaultTags(t), alerts[0])
	if err != nil {
		t.Fatal(err)
	}
	if c.LastQuiet == nil || c.LastQuiet.Version != "sha-aaaaaaa" {
		t.Errorf("last quiet version %+v", c.LastQuiet)
	}
}

func TestClustersOfOneChart(t *testing.T) {
	o := oneChart(t, true)
	o.deploy("api", "prod", "2222bbb", 26, chartAt("2.1.0", "2222bbb"), onCluster("eu"))
	o.deploy("api", "prod", "2222bbb", 25, chartAt("2.0.0", "2222bbb"), onCluster("us"))
	r, err := Diff(t.Context(), o.st, o.resolver(), "staging", "prod", time.Time{}, store.AggScope{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range r.Rows[0].BClusters {
		got = append(got, c.Cluster+" "+c.Version)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"eu api@2.1.0", "us api@2.0.0"}) {
		t.Errorf("%q", got)
	}
}

func TestDiffRowUnsure(t *testing.T) {
	for name, c := range map[string]struct {
		row  DiffRow
		want bool
	}{
		"same commit":           {DiffRow{Basis: BasisManifests, InSync: true}, true},
		"other commits":         {DiffRow{Basis: BasisManifests}, false},
		"same image":            {DiffRow{Basis: BasisImage, InSync: true, AChart: "1", BChart: "1"}, false},
		"same chart":            {DiffRow{Basis: BasisChart, InSync: true, AChart: "1", BChart: "1"}, true},
		"its images can differ": {DiffRow{Basis: BasisChart, AChart: "1", BChart: "1"}, true},
		"other charts":          {DiffRow{Basis: BasisChart, AChart: "1", BChart: "2"}, false},
		"one env":               {DiffRow{Basis: BasisChart, AChart: "1", OnlyIn: "dev"}, false},
		"clusters differ":       {DiffRow{Basis: BasisChart, AChart: "1", BChart: "1", AClusters: []ClusterVersion{{}}}, false},
		"no version known":      {DiffRow{Basis: BasisChart, InSync: true}, true},
	} {
		if got := c.row.Unsure(); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
