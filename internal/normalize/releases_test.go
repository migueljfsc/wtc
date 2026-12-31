package normalize

import (
	"maps"
	"slices"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

func releases(t *testing.T, named map[string]string, tags ...[3]string) *TagResolver {
	t.Helper()
	r, err := NewTagResolver(nil)
	if err != nil {
		t.Fatal(err)
	}
	var all []model.GitTag
	for _, tag := range tags {
		all = append(all, model.GitTag{Repo: tag[0], Name: tag[1], Commit: tag[2]})
	}
	return r.With(NewReleases(all, func(t model.GitTag) string { return named[t.Repo] }))
}

func TestCommitOfAVersion(t *testing.T) {
	r := releases(t, map[string]string{"acme/shop-checkout": "checkout"},
		[3]string{"acme/api", "v1.4.2", "aaa1111"},
		[3]string{"acme/api", "v1.5.0-rc.1", "aaa2222"},
		[3]string{"acme/api", "nightly", "aaa3333"},
		[3]string{"acme/api", "v1.6.0", ""}, // one that says no commit
		[3]string{"acme/web", "1.4.2", "bbb1111"},
		[3]string{"acme/web", "release-7", "bbb2222"},
		[3]string{"acme/shop-checkout", "v3.0.0", "ccc1111"},
		// One repo with several services.
		[3]string{"acme/platform", "auth-v1.4.2", "ddd1111"},
		[3]string{"acme/platform", "mail/v1.4.2", "ddd2222"},
		[3]string{"acme/platform", "@acme/cron@1.4.2", "ddd3333"},
		[3]string{"acme/platform", "v9.0.0", "ddd4444"},
		// The chart of the service has its own versions.
		[3]string{"acme/charts", "api-1.4.2", "eee1111"},
		// Two repos could be meant.
		[3]string{"acme/search", "v1.0.0", "fff1111"},
		[3]string{"emca/search", "v1.0.0", "fff2222"},
	)
	for _, c := range []struct{ image, service, want string }{
		{"1.4.2", "api", "aaa1111"},
		{"v1.4.2", "api", "aaa1111"},
		{"1.6.0", "api", ""},
		{"1.4.2@sha256:0123456789abcdef", "api", "aaa1111"},
		{"ghcr.io/acme/api:1.4.2", "", "aaa1111"},
		{"api:1.4.2", "", "aaa1111"},
		{"mail:1.4.2", "", "ddd2222"},
		{"ghcr.io/acme/api:1.4.2", "backend", "aaa1111"},
		{"1.5.0-rc.1", "api", "aaa2222"},
		{"v1.4.2", "web", "bbb1111"},
		{"7", "web", "bbb2222"},
		{"release-7", "web", "bbb2222"},
		{"3.0.0", "checkout", "ccc1111"},
		{"1.4.2", "auth", "ddd1111"},
		{"1.4.2", "mail", "ddd2222"},
		{"1.4.2", "cron", "ddd3333"},
		{"ghcr.io/acme/platform:auth-v1.4.2", "", "ddd1111"},

		{"sha-abc1234", "api", "abc1234"}, // no version, but a commit
		{"1.4.3", "api", ""},
		{"nightly", "api", ""}, // moves
		{"1.4.2", "", ""},
		{"1.4.2", "redis", ""},
		{"9.0.0", "auth", ""}, // perhaps, but nothing says so
		{"1.4.2", "platform", ""},
		{"1.0.0", "search", ""},
		{"api@1.4.2", "api", ""}, // a chart
		{"", "api", ""},
	} {
		if got := r.Commit(c.image, c.service); got != c.want {
			t.Errorf("Commit(%q, %q) = %q, want %q", c.image, c.service, got, c.want)
		}
	}

	if got := r.Versions("aaa1111ffffffffffffffffffffffffffffffff"); !slices.Equal(got, []string{"1.4.2"}) {
		t.Errorf("versions of the commit: %q", got)
	}
	if got := r.Named("v1.4.2"); !maps.Equal(got, map[string]string{
		"acme/api": "aaa1111", "acme/web": "bbb1111", "acme/charts api": "eee1111",
		"acme/platform auth": "ddd1111", "acme/platform mail": "ddd2222", "acme/platform cron": "ddd3333",
	}) {
		t.Errorf("commits with the version: %q", got)
	}
	if got := r.Named("auth-v1.4.2"); !maps.Equal(got, map[string]string{"acme/platform auth": "ddd1111"}) {
		t.Errorf("commits with the version of one service: %q", got)
	}
	plain, _ := NewTagResolver(nil)
	if got := plain.Commit("1.4.2", "api") + plain.Commit("sha-abc1234", "api"); got != "abc1234" || plain.Versions("aaa1111") != nil {
		t.Errorf("without git tags: %q", got)
	}
}
