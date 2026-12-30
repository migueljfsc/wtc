// Package web holds the portal: ui/ builds it into static/portal, which isn't in git.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:static
var static embed.FS

// Portal returns the files of the web interface. A wtc from `go install` has none, and says
// so in the browser.
func Portal() fs.FS {
	for _, dir := range []string{"static/portal", "static/unbuilt"} {
		files, err := fs.Sub(static, dir)
		if err != nil {
			continue
		}
		if _, err := fs.Stat(files, "index.html"); err == nil {
			return files
		}
	}
	return nil
}
