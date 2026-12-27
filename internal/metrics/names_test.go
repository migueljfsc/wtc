package metrics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// Prometheus and Grafana show nothing at all for a name that doesn't exist, so nobody
// would notice that the docs, alerts or dashboards ask for one.
func TestNamesAreKnown(t *testing.T) {
	const guide = "../../docs/setup/metrics.md"
	chart := func(pattern string) []string { return files(t, "../../deploy/helm/wtc/files/"+pattern) }

	known := names(t, regexp.MustCompile(`"(wtc_[a-z0-9_]+)"`), files(t, "metrics.go", "../store/metrics.go", "../server/metrics.go")...)
	name := regexp.MustCompile(`\b(wtc_[a-z0-9_]+)`)
	told := names(t, name, guide)
	for n := range known {
		if !told[n] {
			t.Errorf("%s isn't in %s", n, guide)
		}
	}
	part := regexp.MustCompile(`_(bucket|sum|count)$`)
	for _, file := range append(append(chart("alerts.yaml"), chart("dashboards/*.json")...), guide) {
		for n := range names(t, name, file) {
			if !known[n] && !known[part.ReplaceAllString(n, "")] {
				t.Errorf("%s: there is no metric %s", file, n)
			}
		}
	}
}

func TestDashboards(t *testing.T) {
	uids := map[string]string{}
	for _, file := range files(t, "../../deploy/helm/wtc/files/dashboards/*.json") {
		var d struct {
			UID, Title string
			Panels     []struct {
				ID                 int
				Title, Description string
			}
		}
		if err := json.Unmarshal(read(t, file), &d); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if d.UID == "" || uids[d.UID] != "" {
			t.Errorf("%s: uid %q is empty or also that of %s", file, d.UID, uids[d.UID])
		}
		uids[d.UID] = file
		ids := map[int]bool{}
		for _, p := range d.Panels {
			if ids[p.ID] || p.Title == "" || p.Description == "" {
				t.Errorf("%s: panel %d %q needs its own id, a title and a description", file, p.ID, p.Title)
			}
			ids[p.ID] = true
		}
	}
	if len(uids) == 0 {
		t.Error("no dashboards")
	}
}

func files(t *testing.T, patterns ...string) []string {
	t.Helper()
	var out []string
	for _, p := range patterns {
		found, err := filepath.Glob(p)
		if err != nil || len(found) == 0 {
			t.Fatalf("no files at %s: %v", p, err)
		}
		out = append(out, found...)
	}
	return out
}

func read(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func names(t *testing.T, of *regexp.Regexp, files ...string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, f := range files {
		for _, m := range of.FindAllSubmatch(read(t, f), -1) {
			out[string(m[1])] = true
		}
	}
	if len(out) == 0 {
		t.Fatalf("no metrics in %v", files)
	}
	return out
}
