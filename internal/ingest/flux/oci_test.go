package flux

import (
	"slices"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/normalize"
)

const ociCommit = "fba91e8bf8d0180b6e1c4f6f173e25663b8a23a9"

// Manifests from an OCI registry have a digest as their revision. The commit is in
// what CI wrote into the artifact.
func TestGoldenKustomizationFromOCI(t *testing.T) {
	ev, _, repeats := Normalize(loadEvent(t, "kustomization_oci.json"), testNow)
	if err := ev.Validate(); err != nil {
		t.Fatal(err)
	}
	if ev.Ref != ociCommit || ev.Artifact != "" {
		t.Errorf("ref %q, artifact %q; want it like a deploy from git", ev.Ref, ev.Artifact)
	}
	for _, want := range []string{`"revision":"latest@sha256:85089a70`, `"originRevision":"main@sha1:` + ociCommit} {
		if !strings.Contains(ev.Payload, want) {
			t.Errorf("payload %s lacks %s", ev.Payload, want)
		}
	}
	// Another push of the same commit can have other contents.
	if !strings.Contains(repeats.State, ":latest@sha256:85089a70") {
		t.Errorf("state %q", repeats.State)
	}
}

func TestKustomizationFromOCIWithoutCommit(t *testing.T) {
	ev, _, _ := Normalize(loadEvent(t, "kustomization_oci_no_origin.json"), testNow)
	if ev.Ref != "" || !strings.HasPrefix(ev.Artifact, "shop-nothing@") || !strings.Contains(ev.Artifact, "@sha256:1a8a1ea9") {
		t.Errorf("ref %q, artifact %q", ev.Ref, ev.Artifact)
	}
	if strings.Contains(ev.Payload, "originRevision") {
		t.Errorf("payload %s", ev.Payload)
	}
}

func TestCommitOfAnArtifact(t *testing.T) {
	tags, err := normalize.NewTagResolver(nil)
	if err != nil {
		t.Fatal(err)
	}
	const digest = "@sha256:85089a7000000000000000000000000000000000000000000000000000000000"
	for _, tt := range []struct{ revision, origin, want string }{
		{"latest" + digest, "main@sha1:" + ociCommit, ociCommit},
		{"latest" + digest, "v1.2.0@sha1:" + ociCommit, ociCommit},
		{"latest" + digest, "main@sha1:fba91e8", "fba91e8"},
		{"latest" + digest, "main/" + ociCommit, ociCommit},         // before Flux 2
		{"latest" + digest, "feature/x/" + ociCommit, ociCommit},    // likewise, a branch with a slash
		{"latest" + digest, ociCommit, ociCommit},                   // most tools that push to a registry
		{"latest" + digest, "sha-fba91e8", "fba91e8"},               // as tag_patterns say
		{"1.4.2-fba91e8" + digest, "", "fba91e8"},                   // the artifact's own tag
		{"1.4.2-fba91e8" + digest, "v1.4.2", "fba91e8"},             //
		{"1.4.2-aaaaaaa" + digest, "main@sha1:fba91e8", "fba91e8"},  // the annotation knows better
		{"sha256:" + strings.Repeat("a", 64), ociCommit, ociCommit}, // pinned by digest
		{"latest" + digest, "v1.2.0", ""},
		{"latest" + digest, "20261226", ""},
		{"latest" + digest, "release/20261226", ""},
		{"latest" + digest, "", ""},
	} {
		fe := loadEvent(t, "kustomization_oci.json")
		fe.Metadata["revision"], fe.Metadata["originRevision"] = tt.revision, tt.origin
		fe.Tags = tags
		ev, _, _ := Normalize(fe, testNow)
		if ev.Ref != tt.want || (ev.Artifact == "") != (tt.want != "") {
			t.Errorf("%s from %q: ref %q, artifact %q; want %q", tt.revision[:12], tt.origin, ev.Ref, ev.Artifact, tt.want)
		}
	}

	// A chart's version can look like such a tag, but the chart isn't the manifests.
	fe := loadEvent(t, "helmrelease_oci_upgraded.json")
	fe.Tags = tags
	fe.Metadata["revision"], fe.Metadata["originRevision"] = "2.0.0-fba91e8", "main@sha1:"+ociCommit
	if ev, _, _ := Normalize(fe, testNow); ev.Ref != "" || ev.Artifact != "api@2.0.0-fba91e8" {
		t.Errorf("chart: ref %q, artifact %q", ev.Ref, ev.Artifact)
	}
}

// Pinned by digest, an artifact has no tag, and a digest is no commit.
func TestDigestIsNoCommit(t *testing.T) {
	loose, err := normalize.NewTagResolver([]string{`(?P<sha>[0-9a-f]{7,40})$`})
	if err != nil {
		t.Fatal(err)
	}
	fe := loadEvent(t, "kustomization_oci_no_origin.json")
	fe.Tags = loose
	fe.Metadata["revision"] = "sha256:" + strings.Repeat("a", 64)
	if ev, _, _ := Normalize(fe, testNow); ev.Ref != "" || ev.Artifact == "" {
		t.Errorf("ref %q, artifact %q", ev.Ref, ev.Artifact)
	}
	fe.Metadata["revision"] = "build-fba91e8@sha256:" + strings.Repeat("a", 64)
	if ev, _, _ := Normalize(fe, testNow); ev.Ref != "fba91e8" {
		t.Errorf("ref %q from the tag", ev.Ref)
	}
}

func TestAppliedByFromOCI(t *testing.T) {
	a := AppliedBy(loadEvent(t, "kustomization_oci_progressing.json"))
	if a == nil || a.Ref != ociCommit || !slices.Equal(a.Releases, []Object{{"default", "api"}}) {
		t.Errorf("%+v", a)
	}
}
