package enrich

import (
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

func pathRule(glob string, set normalize.RuleSet) normalize.Rule {
	return normalize.Rule{Match: normalize.RuleMatch{Source: "github", Paths: []string{glob}}, Set: set}
}

func TestPlace(t *testing.T) {
	envs := []normalize.Rule{
		pathRule("**/overlays/staging/**", normalize.RuleSet{Env: "staging"}),
		pathRule("**/overlays/prod/**", normalize.RuleSet{Env: "prod"}),
	}
	services := []normalize.Rule{
		pathRule("api/**", normalize.RuleSet{Service: "api"}),
		pathRule("web/**", normalize.RuleSet{Service: "web"}),
	}
	diff := "+  newTag: v2"
	for name, c := range map[string]struct {
		rules     []normalize.Rule
		files     []string
		truncated bool
		want      string
	}{
		"each file its own": {append(envs, services...), []string{"api/overlays/staging/k.yaml", "web/overlays/prod/k.yaml"}, false,
			`{"image_bumps":[{"file":"api/overlays/staging/k.yaml","new":"v2","env":"staging","service":"api"},{"file":"web/overlays/prod/k.yaml","new":"v2","env":"prod","service":"web"}]}`},
		"no env for the base": {envs, []string{"api/base/k.yaml", "api/overlays/prod/k.yaml"}, false,
			`{"image_bumps":[{"file":"api/base/k.yaml","new":"v2","env":""},{"file":"api/overlays/prod/k.yaml","new":"v2","env":"prod"}]}`},
		"a file is known even when the list isn't complete": {envs, []string{"api/overlays/prod/k.yaml"}, true,
			`{"image_bumps":[{"file":"api/overlays/prod/k.yaml","new":"v2","env":"prod"}]}`},
		"no tags": {envs, []string{"api/overlays/prod/README.md"}, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e, err := normalize.NewEngine(c.rules)
			if err != nil {
				t.Fatal(err)
			}
			ef := normalize.EventFacts{
				Event: &model.Event{Source: model.SourceGitHub, Kind: model.KindMerge, TS: time.Now()},
				Facts: normalize.Facts{Source: "github"},
			}
			var files []File
			for _, f := range c.files {
				files = append(files, File{f, diff})
			}
			if err := Apply(&ef, Change{Files: files, Truncated: c.truncated}, nil); err != nil {
				t.Fatal(err)
			}
			if err := Place(normalize.NewEngineHolder(e), ef); err != nil {
				t.Fatal(err)
			}
			if ef.Event.Payload != c.want {
				t.Errorf("got  %s\nwant %s", ef.Event.Payload, c.want)
			}
			if ef.Event.Env != "" || ef.Event.Service != "" {
				t.Errorf("the event itself changed: %+v", ef.Event)
			}
		})
	}
}
