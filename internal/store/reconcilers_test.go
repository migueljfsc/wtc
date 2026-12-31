package store

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestReconcilers(t *testing.T) {
	s := openTestStore(t)
	t0 := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
	const api, web = "Kustomization/shop/api", "Kustomization/shop/web"
	note := func(after time.Duration, cluster, object string, every time.Duration) {
		t.Helper()
		if _, err := s.NoteReconciler(t.Context(), cluster, object, every, t0.Add(after)); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(why string, want ...string) {
		t.Helper()
		all, err := s.Reconcilers(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, r := range all {
			line := fmt.Sprintf("%s %s every %s heard %s", r.Cluster, r.Object, r.Every, r.Heard.Sub(t0))
			if !r.Expected.Equal(r.Heard) {
				line += fmt.Sprintf(" expected %s", r.Expected.Sub(t0))
			}
			got = append(got, line)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", why, got, want)
		}
	}

	note(0, "prod", api, 0)
	expect("one that never said when it runs next")

	note(0, "prod", api, 10*time.Minute)
	note(0, "dev", api, time.Minute)
	note(time.Minute, "prod", web, time.Hour)
	expect("three", "dev "+api+" every 1m0s heard 0s", "prod "+api+" every 10m0s heard 0s", "prod "+web+" every 1h0m0s heard 1m0s")

	note(4*time.Minute, "prod", api, 10*time.Minute)
	expect("not worth writing", "dev "+api+" every 1m0s heard 0s", "prod "+api+" every 10m0s heard 0s", "prod "+web+" every 1h0m0s heard 1m0s")

	note(4*time.Minute, "prod", web, 30*time.Minute)
	note(10*time.Minute, "prod", api, 0) // it failed, which says nothing about the next run
	expect("another interval, and a failure", "dev "+api+" every 1m0s heard 0s", "prod "+api+" every 10m0s heard 10m0s", "prod "+web+" every 30m0s heard 4m0s")

	// Nothing came from prod for longer than 30 min and the shortest interval there: that is
	// no news about any of its objects.
	note(50*time.Minute, "prod", api, 10*time.Minute)
	expect("still no outage", "dev "+api+" every 1m0s heard 0s", "prod "+api+" every 10m0s heard 50m0s", "prod "+web+" every 30m0s heard 4m0s")
	note(91*time.Minute, "prod", api, 10*time.Minute)
	expect("an outage", "dev "+api+" every 1m0s heard 0s", "prod "+api+" every 10m0s heard 1h31m0s", "prod "+web+" every 30m0s heard 4m0s expected 1h31m0s")
	note(92*time.Minute, "prod", web, 30*time.Minute)
	expect("back again", "dev "+api+" every 1m0s heard 0s", "prod "+api+" every 10m0s heard 1h31m0s", "prod "+web+" every 30m0s heard 1h32m0s")

	note(140*time.Minute, "prod", web, 30*time.Minute) // by the shortest interval, not by its own
	expect("the other one is back first", "dev "+api+" every 1m0s heard 0s", "prod "+api+" every 10m0s heard 1h31m0s expected 2h20m0s", "prod "+web+" every 30m0s heard 2h20m0s")

	for range 2 {
		if err := s.ForgetReconciler(t.Context(), "prod", web); err != nil {
			t.Fatal(err)
		}
	}
	expect("deleted", "dev "+api+" every 1m0s heard 0s", "prod "+api+" every 10m0s heard 1h31m0s expected 2h20m0s")
}
