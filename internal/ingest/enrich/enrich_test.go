package enrich

import (
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

// Bump extraction over a realistic kustomize promotion patch. Patch content
// synthetic (fixture-first covers the API shape above; this pins the regex
// semantics until a real promotion PR is captured from the demo stack).
func TestBumps(t *testing.T) {
	tests := []struct {
		name string
		file File
		want []model.ImageBump
	}{
		{
			name: "kustomize newTag bump",
			file: File{
				Name: "demo/api/infrastructure/overlays/prod/kustomization.yaml",
				Diff: `@@ -5,7 +5,7 @@ resources:
   - ../../base
 images:
   - name: ghcr.io/migueljfsc/wtc-demo-api
-    newTag: sha-abc1234
+    newTag: sha-def5678`,
			},
			want: []model.ImageBump{{
				File: "demo/api/infrastructure/overlays/prod/kustomization.yaml",
				Old:  "sha-abc1234",
				New:  "sha-def5678",
			}},
		},
		{
			name: "helm values tag with quotes",
			file: File{
				Name: "infrastructure/overlays/staging/values.yaml",
				Diff: `@@ -1,4 +1,4 @@
 image:
   repository: reg/app
-  tag: "1.4.1-aaa1111"
+  tag: "1.4.2-bbb2222"`,
			},
			want: []model.ImageBump{{
				File: "infrastructure/overlays/staging/values.yaml",
				Old:  "1.4.1-aaa1111",
				New:  "1.4.2-bbb2222",
			}},
		},
		{
			name: "addition without removal (first pin)",
			file: File{
				Name: "x/kustomization.yaml",
				Diff: "@@ -0,0 +1,2 @@\n+images:\n+    newTag: sha-abc1234",
			},
			want: []model.ImageBump{{File: "x/kustomization.yaml", New: "sha-abc1234"}},
		},
		{
			name: "comment after the tag (flux image automation marker)",
			file: File{
				Name: "x/kustomization.yaml",
				Diff: "-    newTag: sha-abc1234 # {\"$imagepolicy\": \"flux-system:api:tag\"}\n+    newTag: sha-def5678 # {\"$imagepolicy\": \"flux-system:api:tag\"}",
			},
			want: []model.ImageBump{{File: "x/kustomization.yaml", Old: "sha-abc1234", New: "sha-def5678"}},
		},
		{
			name: "no diff",
			file: File{Name: "k.yaml"},
			want: nil,
		},
		{
			name: "non-yaml ignored",
			file: File{Name: "main.go", Diff: "+\tnewTag: sha-abc1234"},
			want: nil,
		},
		{
			name: "hunk header not misparsed",
			file: File{
				Name: "y.yaml",
				Diff: "@@ -1,3 +1,3 @@\n--- old\n+++ new\n context",
			},
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Bumps(tt.file, nil)
			if len(got) != len(tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("bump %d = %+v, want %+v", i, got[i], tt.want[i])
				}
			}
		})
	}
}
