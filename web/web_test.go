package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// Whether the portal was built or not, there is a page, and all it loads.
func TestPortal(t *testing.T) {
	files := Portal()
	if files == nil {
		t.Fatal("no page at all")
	}
	page, err := fs.ReadFile(files, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	loads := regexp.MustCompile(`(?:src|href)="/([^"]+)"`).FindAllStringSubmatch(string(page), -1)
	if _, err := fs.Stat(static, "static/portal/index.html"); err == nil && len(loads) == 0 {
		t.Errorf("the portal was built, but this isn't it:\n%s", page)
	}
	for _, l := range loads {
		if _, err := fs.Stat(files, l[1]); err != nil {
			t.Errorf("the page loads /%s: %v", l[1], err)
		}
	}
	if !strings.Contains(string(page), "<title>wtc</title>") {
		t.Errorf("not our page:\n%s", page)
	}
}
