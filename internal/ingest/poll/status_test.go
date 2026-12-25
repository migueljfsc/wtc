package poll

import (
	"slices"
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
	sweep := func(min int, failed ...string) {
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
	sweep(3, "acme/api")
	check(t0.Add(2*time.Minute), "acme/api")
	sweep(4)
	check(time.Time{})
}
