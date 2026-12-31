package query

import (
	"slices"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestCommitsBetween(t *testing.T) {
	h := newHistory(t)
	at := func(places ...model.Place) func(*model.Event) {
		return func(e *model.Event) {
			e.Env, e.Service, e.Cluster, e.Places = places[0].Env, places[0].Service, places[0].Cluster, places[1:]
		}
	}
	both := func(a, b func(*model.Event)) func(*model.Event) { return func(e *model.Event) { a(e); b(e) } }
	h.push("first", "aaa0001", 50, both(after("aaa0000"), at(model.Place{Env: "prod", Service: "db"})))
	h.push("second", "aaa0002", 40, both(after("aaa0001"), at(model.Place{Env: "prod", Service: "api"})))
	h.push("third", "aaa0003", 30, both(after("aaa0002"), at(model.Place{Env: "dev", Service: "api"}, model.Place{Env: "prod", Service: "web", Cluster: "eu"}, model.Place{Env: "prod"})))
	h.push("on a branch", "bbb0001", 25, both(both(after("aaa0002"), at(model.Place{Env: "prod", Service: "job"})), otherBranch))
	h.push("nobody knows from where", "ddd0002", 45, both(both(after("fff0009"), at(model.Place{Env: "prod", Service: "job"})), otherBranch))
	h.push("of another repo", "ccc0001", 20, func(e *model.Event) { e.Repo = "acme/web"; e.Env, e.Service = "prod", "shop" })

	for _, c := range []struct {
		after, upTo string
		commits     string
	}{
		{"aaa0001", "aaa0003", "aaa0002 aaa0003"},
		{"aaa0002", "aaa0003", "aaa0003"},
		{"aaa0003", "aaa0003", ""},
		{"aaa0003", "aaa0002", ""}, // it went back
		{"aaa0002", "bbb0001", "bbb0001"},
		{"", "aaa0003", ""},
		{"fff0001", "aaa0003", ""},
		{"ccc0001", "aaa0003", ""},
		{"ddd0002", "aaa0003", ""},
		{"aaa0001", "fff0001", "unknown"},
	} {
		b, err := CommitsBetween(t.Context(), h.st, c.after, c.upTo)
		if err != nil {
			t.Fatal(err)
		}
		got := "unknown"
		if b != nil {
			var shas []string
			for _, n := range b.commits {
				shas = append(shas, n.sha)
			}
			slices.Sort(shas)
			got = strings.Join(shas, " ")
		}
		if got != c.commits {
			t.Errorf("from %q to %q: %q, want %q", c.after, c.upTo, got, c.commits)
		}
	}

	b, err := CommitsBetween(t.Context(), h.st, "aaa0001", "aaa0003")
	if err != nil {
		t.Fatal(err)
	}
	gitChart := `{"chart_commit":"` + sha40("ddd0001") + `","manifests_commit":"` + sha40("aaa0002") + `"}`
	for name, c := range map[string]struct {
		d    model.Event
		want bool
	}{
		"an older one":                 {model.Event{Env: "prod", Service: "api", Ref: sha40("aaa0001")}, true},
		"one that has it":              {model.Event{Env: "prod", Service: "api", Ref: sha40("aaa0002")}, false},
		"a later one":                  {model.Event{Env: "prod", Service: "api", Ref: sha40("aaa0003")}, false},
		"at an unknown commit":         {model.Event{Env: "prod", Service: "api"}, true},
		"a chart from git, that is up": {model.Event{Env: "prod", Service: "api", Ref: sha40("ddd0001"), Payload: gitChart}, false},
		"what the first is about":      {model.Event{Env: "prod", Service: "db", Ref: sha40("aaa0000")}, false},
		"another environment":          {model.Event{Env: "staging", Service: "api", Ref: sha40("aaa0001")}, false},
		"the second place":             {model.Event{Env: "prod", Service: "web", Cluster: "eu", Ref: sha40("aaa0001")}, true},
		"there in another cluster":     {model.Event{Env: "prod", Service: "web", Cluster: "us", Ref: sha40("aaa0001")}, false},
		"in some cluster":              {model.Event{Env: "prod", Service: "api", Cluster: "us", Ref: sha40("aaa0001")}, true},
		"no service":                   {model.Event{Env: "prod", Ref: sha40("aaa0001")}, false},
	} {
		if got := !b.Missing(c.d).IsZero(); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	other := model.Event{Env: "prod", Service: "backend", Cluster: "eu", Ref: sha40("aaa0001")}
	if !b.Missing(other, "").IsZero() || !b.Missing(other, "db").IsZero() || b.Missing(other, "api").IsZero() {
		t.Error("another name")
	}
	both1, second := b.Missing(other, "web", "api"), b.Missing(other, "api")
	if both1.IsZero() || !both1.After(second) {
		t.Errorf("the latest is from %s, and one before it from %s", both1, second)
	}
}
