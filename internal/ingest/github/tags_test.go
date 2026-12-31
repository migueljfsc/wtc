package github

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

func tag(name string, commit int) map[string]any {
	return map[string]any{"name": name, "commit": map[string]any{"sha": fmt.Sprintf("%040d", commit)}}
}

func TestGoldenTags(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/github/rest/tags.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseTags(raw, "migueljfsc/wtc")
	want := []model.GitTag{
		{Source: model.SourceGitHub, Repo: "migueljfsc/wtc", Name: "wtc-ui-v0.72.1", Commit: "b70748d0996fc2fc86bbd32f528d23d34616f98b"},
		{Source: model.SourceGitHub, Repo: "migueljfsc/wtc", Name: "wtc-ui-v0.72.0", Commit: "41398fba17b1fe6a151ea6fe255a8e01657510c6"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %v (%v), want %v", got, err, want)
	}
}

func TestPollerReadsTags(t *testing.T) {
	g := &pagedGitHub{}
	for i := range 250 {
		g.tags = append(g.tags, tag(fmt.Sprintf("v2.%d.0", 999-i), i+1))
	}
	p, st := g.poller(t)
	stored := func() int {
		t.Helper()
		all, err := st.GitTags(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	p.Sweep(t.Context())
	if n := stored(); n != 250 {
		t.Fatalf("%d tags, want 250", n)
	}
	if paid := g.sweeps(p); paid != "" {
		t.Errorf("nothing changed, but paid for %s", paid)
	}

	// GitHub sorts them by name, so a new one can be on any page.
	g.tags = append(g.tags, tag("v1.0.0", 7))
	if paid := g.sweeps(p); paid != "/tags" || stored() != 251 {
		t.Errorf("a tag on the last page: paid for %q, have %d", paid, stored())
	}
	g.tags = append([]map[string]any{tag("v3.0.0", 8)}, g.tags...)
	if paid := g.sweeps(p); paid != "/tags /tags /tags" || stored() != 252 {
		t.Errorf("a tag on the first page: paid for %q, have %d", paid, stored())
	}
}

// The payload of testdata/github/webhook/push.json, for a tag.
func TestWebhookPushedTag(t *testing.T) {
	const commit = "64af1204817fd71e442f365ae464a2f2c12a0d8e"
	body := func(ref, after, head string) []byte {
		return fmt.Appendf(nil, `{"ref":%q,"before":"0000000000000000000000000000000000000000","after":%q,"deleted":%v,
			"repository":{"full_name":"acme/api","default_branch":"main"},"commits":[],"head_commit":%s}`, ref, after, head == "null", head)
	}
	head := `{"id":"` + commit + `","message":"m"}`
	want := model.GitTag{Source: model.SourceGitHub, Repo: "acme/api", Name: "release/v1.0.0", Commit: commit}
	// An annotated tag is an object of its own.
	for _, after := range []string{commit, strings.Repeat("ab", 20)} {
		if got, ok := PushedTag("push", body("refs/tags/release/v1.0.0", after, head)); !ok || got != want {
			t.Errorf("got %v, %v", got, ok)
		}
	}
	for name, raw := range map[string][]byte{
		"a branch":   body("refs/heads/main", commit, head),
		"a deletion": body("refs/tags/v1.0.0", strings.Repeat("0", 40), "null"),
		"nonsense":   []byte("{"),
	} {
		if got, ok := PushedTag("push", raw); ok {
			t.Errorf("%s: got %v", name, got)
		}
	}
	if _, ok := PushedTag("create", body("refs/tags/v1.0.0", commit, head)); ok {
		t.Error("only pushes say which commit it is")
	}
}

func TestParentsOfPushedCommits(t *testing.T) {
	sha := func(n int) string { return fmt.Sprintf("%040d", n) }
	push := func(ref, before string, commits ...int) []string {
		var list []string
		for _, c := range commits {
			list = append(list, fmt.Sprintf(`{"id":%q,"message":"m","timestamp":"2026-12-30T08:00:00Z"}`, sha(c)))
		}
		got, err := ParseWebhook("push", fmt.Appendf(nil, `{"ref":%q,"before":%q,"repository":{"full_name":"acme/api","default_branch":"main"},"commits":[%s]}`,
			ref, before, strings.Join(list, ",")), testNow)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, ef := range got {
			line := strings.TrimLeft(ef.Event.Ref, "0") + ":"
			for _, p := range ef.Facts.Parents {
				line += " " + strings.TrimLeft(p, "0")
			}
			if ef.Facts.OtherBranch {
				line += " on another branch"
			}
			out = append(out, line)
		}
		return out
	}
	if got := push("refs/heads/main", sha(1), 2); !slices.Equal(got, []string{"2: 1"}) {
		t.Errorf("one commit: %q", got)
	}
	// The last one may be a merge, which brings the others.
	if got := push("refs/heads/main", sha(1), 2, 3, 4); !slices.Equal(got, []string{"2: 1", "3: 2", "4: 1 3"}) {
		t.Errorf("several commits: %q", got)
	}
	if got := push("refs/heads/fix/login", sha(0), 2); !slices.Equal(got, []string{"2: on another branch"}) {
		t.Errorf("a new branch: %q", got)
	}
}
