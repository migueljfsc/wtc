package query

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// overlays builds a ledger where one repo holds the app and the overlays of all
// environments, so that Flux applies every commit to each of them.
type overlays struct{ history }

func (o overlays) bump(sha, svc, env string, hours float64, bumps ...string) {
	o.put("bump "+sha, hours, model.KindMerge, func(e *model.Event) {
		e.Ref, e.Service, e.Env = sha40(sha), svc, env
		var files []string
		for _, b := range bumps {
			file, tags, _ := strings.Cut(b, "=")
			before, after, _ := strings.Cut(tags, ">")
			files = append(files, fmt.Sprintf(`{"file":%q,"old":%q,"new":%q}`, file, before, after))
		}
		e.Payload = `{"image_bumps":[` + strings.Join(files, ",") + `]}`
	})
}

func (o overlays) commit(sha string, hours float64) {
	o.put("commit "+sha, hours, model.KindMerge, func(e *model.Event) { e.Ref = sha40(sha) })
}

func (o overlays) apply(sha string, hours float64, envs ...string) {
	for _, env := range envs {
		o.deploy("api", env, sha, hours, manifests(sha))
	}
}

func manifests(sha string) func(*model.Event) {
	return func(e *model.Event) { e.Artifact, e.Ref = "", sha40(sha) }
}

func onCluster(name string) func(*model.Event) {
	return func(e *model.Event) { e.Cluster = name; e.DedupKey += name }
}

const devFile, prodFile = "infrastructure/overlays/dev/k.yaml", "infrastructure/overlays/prod/k.yaml"

func TestImageOfADeploy(t *testing.T) {
	both := func(o overlays) {
		o.bump("aaa1111", "api", "prod", 9, prodFile+"=1.0>1.1")
		o.bump("bbb2222", "api", "dev", 8, devFile+"=1.1>1.2")
	}
	for name, c := range map[string]struct {
		history func(overlays)
		commit  string
		deploy  func(*model.Event)
		want    string
	}{
		"its own env's tag":  {func(o overlays) { both(o) }, "bbb2222", nil, "1.1"},
		"through a commit":   {func(o overlays) { both(o); o.commit("ccc3333", 7) }, "ccc3333", nil, "1.1"},
		"an unknown commit":  {func(o overlays) { both(o) }, "ddd4444", nil, ""},
		"nothing set a tag":  {func(o overlays) { o.commit("ccc3333", 7) }, "ccc3333", nil, ""},
		"back to old commit": {func(o overlays) { both(o); o.bump("ccc3333", "api", "prod", 7, prodFile+"=1.1>1.3") }, "aaa1111", nil, "1.1"},
		"one PR for two envs": {func(o overlays) {
			both(o)
			o.bump("ccc3333", "api", "dev", 7, devFile+"=1.2>1.3", prodFile+"=1.1>1.2")
		}, "ccc3333", nil, ""},
		"two images": {func(o overlays) {
			o.bump("ccc3333", "api", "prod", 7, prodFile+"=1.2>1.3", prodFile+"=v4>v5")
		}, "ccc3333", nil, ""},
		"an automation that doesn't say what it set": {func(o overlays) {
			both(o)
			o.put("push", 7, model.KindPush, func(e *model.Event) {
				e.Source, e.Service, e.Env, e.Ref = model.SourceFlux, "api", "prod", "ccc3333"
			})
		}, "ccc3333", nil, ""},
		"a bump without an env": {func(o overlays) { both(o); o.bump("ccc3333", "api", "", 7, "k.yaml=1.2>1.3") }, "ccc3333", nil, ""},
		"a bump without a service": {func(o overlays) {
			both(o)
			o.bump("ccc3333", "", "prod", 7, prodFile+"=1.1>1.3")
		}, "ccc3333", nil, ""},
		"in another repo": {func(o overlays) {
			both(o)
			o.put("other", 7, model.KindMerge, func(e *model.Event) {
				e.Repo, e.Ref, e.Payload = "acme/other", sha40("eee5555"), `{"image_bumps":[{"old":"1","new":"2"}]}`
			})
			o.commit("ccc3333", 6)
		}, "ccc3333", nil, "1.1"},
		"a chart": {both, "bbb2222", func(e *model.Event) { e.Ref, e.Artifact = "", "api@1.0.0" }, ""},
		"what the next one replaced": {func(o overlays) {
			o.commit("ccc3333", 7)
			o.bump("ddd4444", "api", "dev", 6, devFile+"=3>4")
			o.bump("eee5555", "api", "prod", 5, prodFile+"=1.1>1.2")
		}, "ccc3333", nil, "1.1"},
		"something came between": {func(o overlays) {
			o.commit("ccc3333", 7)
			o.bump("ddd4444", "api", "", 6, "k.yaml=1.0>1.1")
			o.bump("eee5555", "api", "prod", 5, prodFile+"=1.1>1.2")
		}, "ccc3333", nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			o := overlays{newHistory(t)}
			c.history(o)
			muts := []func(*model.Event){manifests(c.commit)}
			if c.deploy != nil {
				muts = append(muts, c.deploy)
			}
			o.deploy("api", "prod", c.commit, 1, muts...)
			deploys, err := o.st.LatestSucceededDeploys(t.Context(), []string{"prod"}, time.Time{}, store.AggScope{})
			if err != nil || len(deploys) != 1 {
				t.Fatal(deploys, err)
			}
			img, err := imagesFor(t.Context(), o.st, deploys, time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			if got := img.tag(deploys[0]); got != c.want {
				t.Errorf("runs %q, want %q", got, c.want)
			}
			if img, err = imagesNear(t.Context(), o.st, deploys); err != nil || img.of(deploys[0]).tag != c.want {
				t.Errorf("without looking further than needed: %q, %v", img.of(deploys[0]).tag, err)
			}
			o.age()
		})
	}
}

// A push by Flux image automation has the name of the automation, not the service.
func TestImageAfterAutomation(t *testing.T) {
	for name, c := range map[string]struct{ old, want string }{
		"about this service": {"1.1", ""},
		"about another":      {"7.0", "1.1"},
	} {
		t.Run(name, func(t *testing.T) {
			o := overlays{newHistory(t)}
			o.bump("aaa1111", "api", "prod", 9, prodFile+"=1.0>1.1")
			o.put("automation", 8, model.KindPush, func(e *model.Event) {
				e.Source, e.Repo, e.Service, e.Env, e.Ref = model.SourceFlux, "", "images", "", "ccc3333"
				e.Payload = `{"image_bumps":[{"old":"` + c.old + `","new":"9.9"}]}`
			})
			o.apply("ccc3333", 1, "prod")
			r, err := VersionMatrix(t.Context(), o.st, o.resolver(), []string{"prod"}, time.Time{}, store.AggScope{}, model.Previews{"pr-*"})
			if err != nil {
				t.Fatal(err)
			}
			if got := r.Services[0].Cells["prod"].Tag; got != c.want {
				t.Errorf("runs %q, want %q", got, c.want)
			}
			o.age()
		})
	}
}

func TestDiffByImage(t *testing.T) {
	type want struct {
		inSync bool
		basis  string
		a, b   string
	}
	for name, c := range map[string]struct {
		history func(overlays)
		want    want
	}{
		"one commit, two images": {func(o overlays) {
			o.bump("aaa1111", "api", "prod", 9, prodFile+"=1.0>1.1")
			o.bump("bbb2222", "api", "dev", 8, devFile+"=1.1>1.2")
			o.apply("bbb2222", 7, "dev", "prod")
		}, want{false, BasisImage, "1.2", "1.1"}},
		"two commits, one image": {func(o overlays) {
			o.bump("aaa1111", "api", "dev", 9, devFile+"=1.1>1.2")
			o.bump("bbb2222", "api", "prod", 8, prodFile+"=1.1>1.2")
			o.apply("aaa1111", 8.5, "dev")
			o.apply("bbb2222", 7, "prod")
		}, want{true, BasisImage, "1.2", "1.2"}},
		"one commit, nothing known": {func(o overlays) {
			o.apply("bbb2222", 7, "dev", "prod")
		}, want{true, BasisManifests, "bbb2222", "bbb2222"}},
		"only one known": {func(o overlays) {
			o.bump("aaa1111", "api", "prod", 9, prodFile+"=1.0>1.1")
			o.commit("bbb2222", 8)
			o.apply("bbb2222", 7, "dev", "prod")
		}, want{true, BasisManifests, "bbb2222", "bbb2222"}},
		"a tag and an image": {func(o overlays) {
			o.bump("aaa1111", "api", "prod", 9, prodFile+"=1.0>sha-abc1234")
			o.deploy("api", "dev", "abc1234", 8)
			o.apply("aaa1111", 7, "prod")
		}, want{true, BasisImage, "sha-abc1234", "sha-abc1234"}},
		"two tags of an image": {func(o overlays) {
			o.deploy("api", "dev", "abc1234", 8)
			o.deploy("api", "prod", "aaa1111", 7)
		}, want{false, BasisImage, "sha-abc1234", "sha-aaa1111"}},
		"one tag of two images": {func(o overlays) {
			o.deploy("api", "dev", "abc1234", 8)
			o.deploy("api", "prod", "abc1234", 7, func(e *model.Event) { e.Artifact = "ghcr.io/acme/fork:sha-abc1234" })
		}, want{false, BasisImage, "ghcr.io/acme/api:sha-abc1234", "ghcr.io/acme/fork:sha-abc1234"}},
		"one chart": {func(o overlays) {
			for _, env := range []string{"dev", "prod"} {
				o.deploy("api", env, "x", 7, func(e *model.Event) { e.Artifact = "api@1.0.0" })
			}
		}, want{true, BasisChart, "api@1.0.0", "api@1.0.0"}},
	} {
		t.Run(name, func(t *testing.T) {
			o := overlays{newHistory(t)}
			c.history(o)
			r, err := Diff(t.Context(), o.st, o.resolver(), "dev", "prod", time.Time{}, store.AggScope{})
			if err != nil || len(r.Rows) != 1 {
				t.Fatal(r, err)
			}
			if got := (want{r.Rows[0].InSync, r.Rows[0].Basis, r.Rows[0].A, r.Rows[0].B}); got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
			o.age()
		})
	}
}

func TestClustersThatDiffer(t *testing.T) {
	o := overlays{newHistory(t)}
	o.deploy("api", "dev", "bbb2222", 9)
	o.deploy("api", "prod", "aaa1111", 8, onCluster("eu"))
	o.deploy("api", "prod", "bbb2222", 7, onCluster("us"))
	for _, c := range []string{"eu", "us"} {
		o.deploy("web", "prod", "ccc3333", 6, onCluster(c))
		o.deploy("web", "dev", "ccc3333", 6, onCluster(c))
	}
	r, err := Diff(t.Context(), o.st, o.resolver(), "dev", "prod", time.Time{}, store.AggScope{})
	if err != nil || len(r.Rows) != 2 {
		t.Fatal(r, err)
	}
	api, web := r.Rows[0], r.Rows[1]
	if api.InSync || api.AClusters != nil || len(api.BClusters) != 2 {
		t.Errorf("api: %+v", api)
	}
	if !web.InSync || web.AClusters != nil || web.BClusters != nil {
		t.Errorf("web: %+v", web)
	}
	m, err := VersionMatrix(t.Context(), o.st, o.resolver(), nil, time.Time{}, store.AggScope{}, model.Previews{"pr-*"})
	if err != nil {
		t.Fatal(err)
	}
	cell := m.Services[0].Cells["prod"]
	if len(cell.Clusters) != 2 || cell.Clusters[0].Cluster != "us" || cell.Artifact != "ghcr.io/acme/api:sha-bbb2222" || cell.Clusters[0].ID != cell.ID {
		t.Errorf("cell: %+v", cell)
	}
	if c := m.Services[1].Cells["prod"]; c.Clusters != nil || c.Basis != BasisImage {
		t.Errorf("web's cell: %+v", c)
	}
}

func TestWhereByImage(t *testing.T) {
	o := overlays{newHistory(t)}
	o.commit("abc1234", 9) // the change
	o.bump("bbb2222", "api", "dev", 8, devFile+"=sha-0000001>sha-abc1234")
	o.bump("ccc3333", "api", "prod", 7, prodFile+"=sha-0000000>sha-0000001")
	o.apply("abc1234", 9, "dev", "prod")
	o.apply("bbb2222", 8, "dev", "prod")
	o.apply("ccc3333", 7, "dev", "prod")

	envs := func(ref string) (string, *WhereReport) {
		t.Helper()
		r, err := Where(t.Context(), o.st, resolver(t), ref, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range r.Envs {
			out = append(out, e.Env)
		}
		return strings.Join(out, " "), r
	}
	got, r := envs("abc1234")
	if got != "dev" || r.Envs[0].Unknown != nil {
		t.Errorf("abc1234 is in %q: %+v", got, r.Envs)
	}
	if got, _ := envs("ccc3333"); got != "dev prod" {
		t.Errorf("the promotion itself is in %q", got)
	}

	o.commit("ddd4444", 5)
	o.bump("eee5555", "", "", 5.5, "k.yaml=1>2")
	o.apply("ddd4444", 4, "prod")
	if got, r := envs("ddd4444"); got != "prod" || len(r.Envs[0].Unknown) == 0 {
		t.Errorf("ddd4444 is in %q: %+v", got, r.Envs)
	}
}

// A commit's manifests in an environment are no version of the app there.
func TestChangesByImage(t *testing.T) {
	o := overlays{newHistory(t)}
	o.commit("abc1234", 9)
	o.bump("bbb2222", "api", "dev", 8, devFile+"=sha-0000001>sha-abc1234")
	o.bump("ccc3333", "api", "prod", 9.5, prodFile+"=sha-0000000>sha-0000001")
	o.apply("abc1234", 8.9, "dev", "prod")
	o.apply("bbb2222", 7.9, "dev", "prod")
	r, err := Changesets(t.Context(), o.st, resolver(t), pnow.Add(-24*time.Hour), pnow, store.AggScope{}, model.DefaultPreviews)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(r.Changesets, func(c Changeset) bool { return strings.HasPrefix(c.Sha, "abc1234") })
	if i < 0 {
		t.Fatalf("no abc1234 in %+v", r.Changesets)
	}
	var envs []string
	for _, s := range r.Changesets[i].Stages {
		envs = append(envs, s.Env)
	}
	if !slices.Equal(envs, []string{"dev"}) {
		t.Errorf("abc1234 reached %v, want dev only", envs)
	}
}

func TestPendingByImage(t *testing.T) {
	o := overlays{newHistory(t)}
	o.commit("0000001", 12)
	o.pr("7", "Faster search", "ana", "abc1234", 9)
	o.bump("aaa1111", "api", "prod", 10, prodFile+"=sha-0000000>sha-0000001")
	o.bump("bbb2222", "api", "staging", 8, devFile+"=sha-0000001>sha-abc1234")
	o.apply("bbb2222", 7, "staging", "prod")
	o.deploy("web", "staging", "fff6666", 7, manifests("fff6666"))
	o.deploy("web", "prod", "fff6666", 7, manifests("fff6666"))
	r := o.pending(store.AggScope{})
	if len(r.Services) != 1 || r.Services[0].Current != "sha-0000001" || r.Services[0].Next != "sha-abc1234" {
		t.Errorf("services %+v", r.Services)
	}
	if !slices.Equal(r.SameManifests, []string{"web"}) || len(r.Same) != 0 {
		t.Errorf("same commit %v, same %v", r.SameManifests, r.Same)
	}
}

// Two merges in a row: Flux applies the newer commit, which has the older one's
// promotion as well.
func TestWhereSkippedCommit(t *testing.T) {
	o := overlays{newHistory(t)}
	o.commit("abc1234", 9)
	o.apply("abc1234", 9, "dev", "prod")
	o.bump("bbb2222", "api", "prod", 8, prodFile+"=sha-0000001>sha-abc1234")
	o.bump("ccc3333", "api", "dev", 7.99, devFile+"=sha-abc1234>sha-0000009")
	o.apply("ccc3333", 7.9, "dev", "prod")
	o.commit("ddd4444", 5)
	o.apply("ddd4444", 4.9, "dev", "prod")
	for _, ref := range []string{"abc1234", "bbb2222", "sha-abc1234"} {
		r, err := Where(t.Context(), o.st, resolver(t), ref, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(r.Envs, func(e WhereEnv) bool { return e.Env == "prod" })
		if i < 0 {
			t.Errorf("%s isn't in prod: %+v", ref, r.Notes)
			continue
		}
		if e := r.Envs[i]; !refsMatch(e.Applied.Ref, "ccc3333") || e.Intent == nil || !refsMatch(e.Intent.Ref, "bbb2222") || len(e.Unknown) > 0 {
			t.Errorf("%s in prod: %+v, %v", ref, e.Applied, e.Unknown)
		}
	}
}

// wtc record and /ingest/generic don't ask for a status.
func TestImageFromAMergeWithoutStatus(t *testing.T) {
	o := overlays{newHistory(t)}
	for sha, status := range map[string]model.Status{"aaa1111": model.StatusUnknown, "bbb2222": model.StatusFailed} {
		o.put(sha, map[string]float64{"aaa1111": 9, "bbb2222": 8}[sha], model.KindMerge, func(e *model.Event) {
			e.Ref, e.Service, e.Env, e.Status = sha40(sha), "api", "prod", status
			e.Payload = `{"image_bumps":[{"old":"1","new":"` + sha + `"}]}`
		})
	}
	o.apply("bbb2222", 7, "prod")
	r, err := VersionMatrix(t.Context(), o.st, o.resolver(), []string{"prod"}, time.Time{}, store.AggScope{}, model.Previews{"pr-*"})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Services[0].Cells["prod"].Tag; got != "aaa1111" {
		t.Errorf("runs %q", got)
	}
}

// prod gets the manifests of a promotion to staging, and its own tag names no commit.
func TestWhereTagWithoutCommit(t *testing.T) {
	o := overlays{newHistory(t)}
	o.bump("bbb2222", "api", "staging", 8, "overlays/staging/k.yaml=bootstrap>sha-abc1234")
	o.apply("bbb2222", 7.9, "staging", "prod")
	o.commit("ddd4444", 7)
	o.apply("ddd4444", 6.9, "prod")
	o.bump("ccc3333", "api", "prod", 6, prodFile+"=bootstrap>sha-0000001")
	where := func(ref string) *WhereReport {
		t.Helper()
		r, err := Where(t.Context(), o.st, resolver(t), ref, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := where("abc1234"); len(r.Envs) != 1 || r.Envs[0].Env != "staging" {
		t.Errorf("abc1234 is in %+v", r.Envs)
	}
	r := where("ddd4444")
	if len(r.Envs) != 1 || len(r.Envs[0].Unknown) == 0 || !strings.Contains(r.Envs[0].Unknown[0], "bootstrap") {
		t.Errorf("ddd4444 is in %+v", r.Envs)
	}
}

// A shared chart, and CI runs that write their number and commit into the values.
func TestImagesNumberedByRun(t *testing.T) {
	h := newHistory(t)
	bump := func(env, rev, from, to string, hours float64) {
		h.put("deploy "+to+" to "+env, hours, model.KindPush, func(e *model.Event) {
			e.Env, e.Service, e.Ref = env, "api", sha40(rev)
			e.Payload = `{"image_bumps":[{"file":"infrastructure/flux/` + env + `/release.yaml","old":"` + from + `","new":"` + to + `"}]}`
		})
		h.deploy("api", env, rev, hours-0.1, manifests(rev), func(e *model.Event) { e.Artifact = "api@1.0.0" })
	}
	h.pr("1", "login", "ana", "aaaaaaa", 9)
	bump("staging", "d1d1d1d", "100-0000000", "101-aaaaaaa", 8)
	bump("prod", "e1e1e1e", "100-0000000", "101-aaaaaaa", 7)
	h.pr("2", "logout", "ana", "bbbbbbb", 5)
	bump("staging", "d2d2d2d", "101-aaaaaaa", "102-bbbbbbb", 4)

	for ref, want := range map[string]string{"bbbbbbb": "staging", "102-bbbbbbb": "staging", "aaaaaaa": "prod staging"} {
		r, err := Where(t.Context(), h.st, resolver(t), ref, model.DefaultPreviews)
		if err != nil {
			t.Fatal(err)
		}
		var envs []string
		for _, e := range r.Envs {
			envs = append(envs, e.Env)
		}
		if got := strings.Join(envs, " "); got != want {
			t.Errorf("%s is in %q, want %q", ref, got, want)
		}
	}
	p := h.pending(store.AggScope{})
	if len(p.Services) != 1 || len(p.Services[0].Changes) != 1 || !strings.Contains(p.Services[0].Changes[0].Title, "logout") {
		t.Errorf("%+v", p.Services)
	}
}

// Looking no further than needed must give the same answers as looking at everything.
func TestImagesNear(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	oneOf := func(names ...string) string { return names[random.IntN(len(names))] }
	known, further := 0, 0
	for round := range 8 {
		o := overlays{newHistory(t)}
		var shas []string
		for n := range 40 {
			sha := fmt.Sprintf("%03d%04x", n, random.IntN(1<<16))
			hours := float64(24*100) * (1 - float64(n)/40) // months, so that some are out of reach
			switch random.IntN(5) {
			case 0:
				o.commit(sha, hours)
			case 1:
				o.put("push "+sha, hours, model.KindPush, func(e *model.Event) { // by an image automation
					e.Source, e.Repo, e.Service, e.Env, e.Ref = model.SourceFlux, "", oneOf("api", "apps"), oneOf("prod", ""), sha40(sha)
				})
			default:
				o.bump(sha, oneOf("api", "web", ""), oneOf("prod", "dev", ""), hours, fmt.Sprintf("%s=%d>%d", oneOf(prodFile, devFile), n, n+1))
			}
			shas = append(shas, sha)
		}
		var deploys []model.Event
		for n := range 30 {
			e := model.Event{ID: fmt.Sprint(n), Source: model.SourceFlux, Kind: model.KindDeploy, Service: oneOf("api", "web"), Env: oneOf("prod", "dev"), Ref: sha40(oneOf(shas...))}
			if random.IntN(4) == 0 { // a chart from git
				chart := sha40(oneOf(shas...))
				e.Artifact = "api@1.0.0+" + chart[:12]
				e.Payload = fmt.Sprintf(`{"chart_commit":%q,"manifests_commit":%q}`, chart, e.Ref)
			}
			deploys = append(deploys, e)
		}
		for _, name := range []string{"api", "web"} {
			o.deploy(name, "test", "", 1)
		}
		all, err := imagesFor(t.Context(), o.st, deploys, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range deploys { // each by itself, or one that needs everything decides for all
			img, err := imagesNear(t.Context(), o.st, []model.Event{d})
			if err != nil {
				t.Fatal(err)
			}
			if got, want := img.of(d), all.of(d); got != want {
				t.Errorf("round %d, %s in %s at %s: %+v, want %+v", round, d.Service, d.Env, d.Ref[:7], got, want)
			}
			if img.of(d).tag != "" {
				known++
				if len(img.bumps) > 1 {
					further++
				}
			}
		}
		together, err := imagesNear(t.Context(), o.st, deploys)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range deploys {
			if got, want := together.of(d), all.of(d); got != want {
				t.Errorf("round %d, together, %s in %s at %s: %+v, want %+v", round, d.Service, d.Env, d.Ref[:7], got, want)
			}
		}
	}
	if known < 20 || further < 10 || further == known {
		t.Errorf("%d images known, %d by looking further: that proves little", known, further)
	}
}
