package store

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestBlocked(t *testing.T) {
	s := openTestStore(t)
	t0 := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
	note := func(after time.Duration, b model.Blocked) {
		t.Helper()
		b.Heard = t0.Add(after)
		if err := s.NoteBlocked(t.Context(), b); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(why string, want ...string) {
		t.Helper()
		all, err := s.Blocked(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, b := range all {
			got = append(got, fmt.Sprintf("%s %s %s/%s/%s %q since %s heard %s", b.Cluster, b.Object, b.Env, b.Service, b.Owner, b.Reason, b.Since.Sub(t0), b.Heard.Sub(t0)))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", why, got, want)
		}
	}
	api := model.Blocked{Cluster: "prod", Object: "Kustomization/shop/api", Env: "prod", Service: "api", Owner: "shop"}
	web := model.Blocked{Cluster: "prod", Object: "HelmRelease/shop/web", Reason: "dependency 'shop/redis' is not ready"}

	note(0, api)
	note(5*time.Minute, api)
	note(5*time.Minute, web)
	expect("since the first time", `prod HelmRelease/shop/web // "dependency 'shop/redis' is not ready" since 5m0s heard 5m0s`, `prod Kustomization/shop/api prod/api/shop "" since 0s heard 5m0s`)

	web.Reason, web.Env, api.Service = "dependency 'shop/kafka' is not ready", "prod", "backend"
	note(10*time.Minute, web)
	note(10*time.Minute, api)
	expect("the latest word counts", `prod HelmRelease/shop/web prod// "dependency 'shop/kafka' is not ready" since 5m0s heard 10m0s`, `prod Kustomization/shop/api prod/backend/shop "" since 0s heard 10m0s`)

	for range 2 {
		if err := s.Unblock(t.Context(), "prod", api.Object); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Unblock(t.Context(), "dev", web.Object); err != nil {
		t.Fatal(err)
	}
	expect("it went on", `prod HelmRelease/shop/web prod// "dependency 'shop/kafka' is not ready" since 5m0s heard 10m0s`)

	note(12*time.Minute, model.Blocked{Cluster: "dev", Object: "HelmRelease/shop/web", Reason: web.Reason})
	note(12*time.Minute, model.Blocked{Cluster: "prod", Object: "HelmRelease/shop/mail", Reason: "dependency 'shop/redis' is not ready"})
	if err := s.UnblockReason(t.Context(), "prod", web.Reason); err != nil {
		t.Fatal(err)
	}
	expect("what they waited for is there", `dev HelmRelease/shop/web // "dependency 'shop/kafka' is not ready" since 12m0s heard 12m0s`, `prod HelmRelease/shop/mail // "dependency 'shop/redis' is not ready" since 12m0s heard 12m0s`)

	// A HelmRelease goes on without a word if it has nothing to do.
	note(30*time.Minute, api)
	expect("silent for a while", `prod Kustomization/shop/api prod/backend/shop "" since 30m0s heard 30m0s`)
	note(30*time.Minute+model.BlockedSilence, api)
	expect("in time", `prod Kustomization/shop/api prod/backend/shop "" since 30m0s heard 41m0s`)
	note(60*time.Minute, api)
	expect("blocked again", `prod Kustomization/shop/api prod/backend/shop "" since 1h0m0s heard 1h0m0s`)
}
