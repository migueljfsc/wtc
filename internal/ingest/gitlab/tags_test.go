package gitlab

import (
	"bytes"
	"slices"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestGoldenTags(t *testing.T) {
	got, err := parseTags(readFixture(t, apiDir, "tags.json"), "acme/runner")
	want := []model.GitTag{
		{Source: model.SourceGitLab, Repo: "acme/runner", Name: "v19.5.6", Commit: "e8bd9673fbbb899b3d57382dde7dabf68e5d9d53"},
		{Source: model.SourceGitLab, Repo: "acme/runner", Name: "v19.6.3", Commit: "85602ea219afb2da0a9ee6b7f7862beec7506616"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("got %v (%v), want %v", got, err, want)
	}
}

func TestGoldenWebhookPushedTag(t *testing.T) {
	got, ok := PushedTag(readFixture(t, webhookDir, "tag_push.json"))
	want := model.GitTag{Source: model.SourceGitLab, Repo: "jsmith/example", Name: "v1.0.0", Commit: "82b3d5ae55f7080f1e6022629cdb57bfae7cccc7"}
	if !ok || got != want {
		t.Errorf("got %v, %v", got, ok)
	}
	for name, raw := range map[string][]byte{
		"a branch":   readFixture(t, webhookDir, "push_root_only.json"),
		"a deletion": []byte(`{"object_kind":"tag_push","ref":"refs/tags/v1.0.0","checkout_sha":null,"project":{"path_with_namespace":"acme/api"}}`),
		"nonsense":   []byte("{"),
	} {
		if got, ok := PushedTag(raw); ok {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestParentsOfPushedCommits(t *testing.T) {
	const before, commit = "c21a94b7160e486f9c3a2bf6118695c04e6629ce", "fc4f6eb9e2b20994cdd143d93d2057ddbf39d6cc"
	got, err := ParseWebhook(readFixture(t, webhookDir, "push_root_only.json"), testNow)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Facts.Parents, []string{before}) || got[0].Facts.OtherBranch {
		t.Errorf("to the default branch: %+v (%v)", got, err)
	}
	got, err = ParseWebhook([]byte(`{"object_kind":"push","ref":"refs/heads/fix/login","before":"`+before+`",
		"project":{"path_with_namespace":"acme/api","default_branch":"main"},"commits":[{"id":"`+commit+`"}]}`), testNow)
	if err != nil || len(got) != 1 || !got[0].Facts.OtherBranch {
		t.Errorf("to another branch: %+v (%v)", got, err)
	}

	merged := readFixture(t, webhookDir, "merge_request_merged.json")
	for branch, other := range map[string]bool{"main": false, "release/1.x": true} {
		got, err := ParseWebhook(bytes.ReplaceAll(merged, []byte(`"target_branch": "main"`), []byte(`"target_branch": "`+branch+`"`)), testNow)
		if err != nil || len(got) != 1 || got[0].Facts.Branch != branch || got[0].Facts.OtherBranch != other {
			t.Errorf("merged to %s: %+v (%v)", branch, got, err)
		}
	}
}
