package poll

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStatus(t *testing.T) {
	var none *Status
	none.Swept("github", time.Minute, nil, time.Now()) // pollers without one still run
	if len(none.Health()) != 0 {
		t.Error("health from nothing")
	}

	s := NewStatus()
	t0 := time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)
	sweep := func(min int, repos ...string) {
		var failed []Failure
		for i, repo := range repos {
			failed = append(failed, Failure{repo, fmt.Errorf("error %d.%d", min, i)})
		}
		s.Swept("github", time.Minute, failed, t0.Add(time.Duration(min)*time.Minute))
	}
	check := func(since time.Time, repos ...string) {
		t.Helper()
		h := s.Health()
		if len(h) != 1 || h[0].Source != "github" || h[0].Every != time.Minute || !h[0].FailingSince.Equal(since) || !slices.Equal(h[0].Repos, repos) {
			t.Fatalf("%+v, want %v since %v", h, repos, since)
		}
	}
	sweep(0)
	check(time.Time{})
	sweep(1, "acme/web", "acme/web") // two of its resources
	sweep(2, "acme/api", "acme/web")
	check(t0.Add(time.Minute), "acme/web", "acme/api") // longest first
	if e := s.Health()[0].Error; e != "error 2.1" {    // the newest one of the repo named first
		t.Errorf("error %q", e)
	}
	sweep(3, "acme/api")
	check(t0.Add(2*time.Minute), "acme/api")
	sweep(4)
	check(time.Time{})
}

func TestErrorText(t *testing.T) {
	for body, want := range map[string]string{
		`{"message": "Bad credentials", "status": "401"}`:                   "Bad credentials",
		`{"error": "invalid_token", "error_description": "It was revoked"}`: "It was revoked",
		`{"error": "insufficient_scope"}`:                                   "insufficient_scope",
		"<html>\n  <b>Bad gateway</b>":                                      "<html> <b>Bad gateway</b>",
		`{"message": {"base": ["x"]}}`:                                      `{"message": {"base": ["x"]}}`,
		strings.Repeat("a", 300):                                            strings.Repeat("a", 200),
	} {
		if got := ErrorText([]byte(body)); got != want {
			t.Errorf("%s: %q, want %q", body, got, want)
		}
	}
}
