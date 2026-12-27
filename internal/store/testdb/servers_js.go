package testdb

import "testing"

func create(t testing.TB, _ string) string {
	t.Skip("no database servers in the browser")
	return ""
}
