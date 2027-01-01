package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/normalize"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wtc.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.yaml"), true)
	if err != nil {
		t.Fatalf("Load optional missing file: %v", err)
	}
	if cfg.Server.Listen != ":8484" {
		t.Errorf("Listen = %q, want :8484", cfg.Server.Listen)
	}
	if cfg.Server.DB != "./wtc.db" {
		t.Errorf("DB = %q, want ./wtc.db", cfg.Server.DB)
	}
}

func TestLoadMissingRequired(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml"), false); err == nil {
		t.Fatal("Load non-optional missing file: want error, got nil")
	}
}

func TestParseDuration(t *testing.T) {
	tests := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{"60s", 60 * time.Second, false},
		{"10m", 10 * time.Minute, false},
		{"24h", 24 * time.Hour, false},
		{"180d", 180 * 24 * time.Hour, false},
		{"30d", 30 * 24 * time.Hour, false},
		{"2w", 14 * 24 * time.Hour, false},
		{"0.5d", 12 * time.Hour, false},
		{"1d12h", 0, true}, // composite d-forms unsupported by design
		{"nope", 0, true},
	}
	for _, tt := range tests {
		got, err := parseDuration(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("parseDuration(%q) err = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if !tt.wantErr && got != tt.want {
			t.Errorf("parseDuration(%q) = %s, want %s", tt.in, got, tt.want)
		}
	}
}

func TestRetentionConfig(t *testing.T) {
	path := writeFile(t, `
server:
  listen: ":8484"
  db: ./wtc.db
retention:
  keep: 180d
  preview_keep: 30d
  interval: 24h
`)
	cfg, err := Load(path, false)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Retention.Keep.Std() != 180*24*time.Hour {
		t.Errorf("Keep = %s, want 180d", cfg.Retention.Keep.Std())
	}
	if cfg.Retention.PreviewKeep.Std() != 30*24*time.Hour {
		t.Errorf("PreviewKeep = %s, want 30d", cfg.Retention.PreviewKeep.Std())
	}
	if cfg.Retention.Interval.Std() != 24*time.Hour {
		t.Errorf("Interval = %s, want 24h", cfg.Retention.Interval.Std())
	}
}

func TestStorageConfig(t *testing.T) {
	// Default is sqlite with no DSN required.
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.yaml"), true)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Storage.Backend != "sqlite" {
		t.Errorf("default backend = %q, want sqlite", cfg.Storage.Backend)
	}

	for storage, want := range map[string]string{ // the error, "" = none
		"{dsn: 'postgres://u:p@h/wtc'}":                        "storage.dsn goes with storage.backend: postgres or mysql",
		"{backend: sqlite, dsn: /data/wtc.db}":                 "server.db",
		"{backend: postgres}":                                  "requires storage.dsn",
		"{backend: mysql}":                                     "requires storage.dsn",
		"{backend: mariadb, dsn: 'mysql://u:p@h/wtc'}":         "must be sqlite, postgres or mysql",
		"{backend: mysql, dsn: 'postgres://u:p@h/wtc'}":        "is mysql, but storage.dsn is the address of a postgres database",
		"{backend: postgres, dsn: 'mysql://u:p@h/wtc'}":        "is postgres, but storage.dsn is the address of a mysql database",
		"{backend: postgres, dsn: 'postgres://u:p@h/wtc'}":     "",
		"{backend: postgres, dsn: 'host=h user=u dbname=wtc'}": "",
		"{backend: mysql, dsn: 'mysql://u:p@h:3306/wtc'}":      "",
		"{backend: mysql, dsn: 'u:p@tcp(h:3306)/wtc'}":         "",
	} {
		_, err := Load(writeFile(t, "storage: "+storage+"\n"), false)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", storage, err, want)
		}
	}
}

func TestScopeGlobValidation(t *testing.T) {
	base := "server:\n  listen: \":8484\"\n  db: ./wtc.db\n"

	// github: any glob form is fine — discovery there is affiliation-bounded.
	path := writeFile(t, base+"sources:\n  github:\n    repos: [\"my-org/*\", \"*/deploy-*\", \"exact/repo\"]\n")
	if _, err := Load(path, false); err != nil {
		t.Errorf("github globs: %v", err)
	}

	// gitlab: glob with a static namespace prefix is fine.
	path = writeFile(t, base+"sources:\n  gitlab:\n    projects: [\"my-group/*\", \"group/sub/prefix-*\"]\n")
	if _, err := Load(path, false); err != nil {
		t.Errorf("gitlab scoped globs: %v", err)
	}

	// gitlab: unscoped glob is fatal — no bounded discovery call exists.
	for _, bad := range []string{"*", "*/x", "pre*/x"} {
		path = writeFile(t, base+"sources:\n  gitlab:\n    projects: [\""+bad+"\"]\n")
		if _, err := Load(path, false); err == nil {
			t.Errorf("gitlab unscoped glob %q: want error", bad)
		}
	}
}

func TestWebhooksConfig(t *testing.T) {
	t.Setenv("TEST_GRAFANA_TOKEN", "graf-sekrit")
	path := writeFile(t, `
server:
  listen: ":8484"
  db: ./wtc.db
sources:
  webhooks:
    - name: grafana
      preset: grafana
      auth:
        token: ${TEST_GRAFANA_TOKEN}
        header: Authorization
    - name: harbor
      auth:
        hmac: { secret: xyz, header: X-Sig, algo: sha256 }
      dedup_key: 'harbor:{{ .id }}'
      mapping: { kind: build, title: 'Harbor {{ .id }}' }
      facts: { service: '{{ .repo }}' }
`)
	cfg, err := Load(path, false)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Sources.Webhooks) != 2 {
		t.Fatalf("webhooks = %d, want 2", len(cfg.Sources.Webhooks))
	}
	g := cfg.Sources.Webhooks[0]
	if g.Name != "grafana" || g.Preset != "grafana" || g.Auth.Token != "graf-sekrit" || g.Auth.Header != "Authorization" {
		t.Errorf("grafana webhook = %+v", g)
	}
	h := cfg.Sources.Webhooks[1]
	if h.Auth.HMAC == nil || h.Auth.HMAC.Header != "X-Sig" || h.DedupKey != "harbor:{{ .id }}" {
		t.Errorf("harbor webhook = %+v (hmac %+v)", h, h.Auth.HMAC)
	}
	if h.Facts["service"] != "{{ .repo }}" {
		t.Errorf("harbor facts = %v", h.Facts)
	}
}

func TestLoadFileAndVarExpansion(t *testing.T) {
	t.Setenv("TEST_WTC_TOKEN", "sekrit")
	t.Setenv("TEST_WTC_EMPTY_TOKEN", "") // set-but-empty is allowed and filtered
	path := writeFile(t, `
server:
  listen: ":9999"
  db: /data/wtc.db
auth:
  api_tokens:
    - ${TEST_WTC_TOKEN}
    - ${TEST_WTC_EMPTY_TOKEN}
`)
	cfg, err := Load(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Listen != ":9999" {
		t.Errorf("Listen = %q, want :9999", cfg.Server.Listen)
	}
	if len(cfg.Auth.APITokens) != 1 || cfg.Auth.APITokens[0] != "sekrit" {
		t.Errorf("APITokens = %v, want [sekrit] (empty-expansion dropped)", cfg.Auth.APITokens)
	}
}

func TestVarInCommentIsIgnored(t *testing.T) {
	// A ${VAR} in a commented-out line must NOT be treated as a live
	// reference — this is exactly `make run` with the sources block disabled.
	path := writeFile(t, `
server:
  db: /data/wtc.db
auth:
  api_tokens: [dev-token]
# sources:
#   github:
#     api_token: ${WTC_GH_API_TOKEN}   # unset, but commented — must not error
  read_tokens: [feed] # trailing ${ALSO_UNSET} in a comment
`)
	cfg, err := Load(path, false)
	if err != nil {
		t.Fatalf("commented ${VAR} must not error: %v", err)
	}
	if cfg.Server.DB != "/data/wtc.db" {
		t.Errorf("DB = %q", cfg.Server.DB)
	}
}

func TestUnsetVarIsError(t *testing.T) {
	path := writeFile(t, `
server:
  db: ${TEST_WTC_DEFINITELY_UNSET_DB}
`)
	_, err := Load(path, false)
	if err == nil {
		t.Fatal("Load with unset ${VAR}: want error (silent empty expansion loses the ledger), got nil")
	}
	if !strings.Contains(err.Error(), "TEST_WTC_DEFINITELY_UNSET_DB") {
		t.Errorf("error %q must name the unset variable", err)
	}
}

func TestEmptyCriticalFieldsRejected(t *testing.T) {
	for _, body := range []string{
		"server:\n  db: \"\"\n",
		"server:\n  listen: \"\"\n",
	} {
		path := writeFile(t, body)
		if _, err := Load(path, false); err == nil {
			t.Errorf("Load(%q): want error for empty critical field, got nil", body)
		}
	}

	// A var set to "" expands to YAML null, which yaml.v3 skips — the
	// default survives. Safe (never an empty path), just worth pinning.
	t.Setenv("TEST_WTC_EMPTY", "")
	path := writeFile(t, "server:\n  db: ${TEST_WTC_EMPTY}\n")
	cfg, err := Load(path, false)
	if err != nil {
		t.Fatalf("Load with empty-expanded db: %v", err)
	}
	if cfg.Server.DB != "./wtc.db" {
		t.Errorf("DB = %q, want default ./wtc.db when expansion yields null", cfg.Server.DB)
	}
}

func TestBareDollarUntouched(t *testing.T) {
	path := writeFile(t, `
server:
  db: "/data/$notavar-and-${}-stay.db"
`)
	cfg, err := Load(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.DB != "/data/$notavar-and-${}-stay.db" {
		t.Errorf("DB = %q, bare $ must be preserved", cfg.Server.DB)
	}
}

func TestGitHubSourceConfig(t *testing.T) {
	t.Setenv("TEST_WTC_GH_TOKEN", "ghtok")
	path := writeFile(t, `
sources:
  github:
    api_token: ${TEST_WTC_GH_TOKEN}
    poll_interval: 90s
    repos: [org/app-api, org/app-web]
`)
	cfg, err := Load(path, false)
	if err != nil {
		t.Fatal(err)
	}
	gh := cfg.Sources.GitHub
	if gh.APIToken != "ghtok" {
		t.Errorf("APIToken = %q", gh.APIToken)
	}
	if gh.PollInterval.Std() != 90*time.Second {
		t.Errorf("PollInterval = %v, want 90s", gh.PollInterval.Std())
	}
	if len(gh.Repos) != 2 || gh.Repos[0] != "org/app-api" {
		t.Errorf("Repos = %v", gh.Repos)
	}
	// Defaults survive partial config.
	if gh.Backfill.Std() != 24*time.Hour {
		t.Errorf("Backfill = %v, want default 24h", gh.Backfill.Std())
	}

	// Bad duration is a load error, not a silent zero.
	bad := writeFile(t, "sources:\n  github:\n    poll_interval: fast\n")
	if _, err := Load(bad, false); err == nil {
		t.Error("Load with poll_interval 'fast': want error")
	}
}

func TestEnvOverrides(t *testing.T) {
	t.Setenv("WTC_SERVER_LISTEN", ":7777")
	t.Setenv("WTC_API_TOKEN", "env-token")
	path := writeFile(t, `
server:
  listen: ":9999"
auth:
  api_tokens: [file-token]
`)
	cfg, err := Load(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Listen != ":7777" {
		t.Errorf("Listen = %q, env override must win", cfg.Server.Listen)
	}
	want := []string{"file-token", "env-token"}
	if len(cfg.Auth.APITokens) != 2 || cfg.Auth.APITokens[0] != want[0] || cfg.Auth.APITokens[1] != want[1] {
		t.Errorf("APITokens = %v, want %v", cfg.Auth.APITokens, want)
	}
}

func TestEnvOrder(t *testing.T) {
	cfg, err := Load(writeFile(t, "env_order: [lab, preview, live]\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := NewView(cfg).EnvOrder, []string{"lab", "preview", "live"}; !slices.Equal(got, want) {
		t.Errorf("EnvOrder = %v, want %v", got, want)
	}
	for _, bad := range []string{`env_order: [dev, ""]`, "env_order: [dev, prod, Dev]"} {
		if _, err := Load(writeFile(t, bad+"\n"), false); err == nil {
			t.Errorf("Load(%s): want error", bad)
		}
	}
	def := Default()
	if got := NewView(&def).EnvOrder; got == nil || len(got) != 0 {
		t.Errorf("unset EnvOrder = %#v, want an empty list", got)
	}
}

func TestReadTokens(t *testing.T) {
	t.Setenv("WTC_READ_TOKEN", "from-env")
	path := writeFile(t, "auth:\n  api_tokens: [full]\n  read_tokens: [\"\", from-file, from-env]\n")
	cfg, err := Load(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"from-file", "from-env"}; !slices.Equal(cfg.Auth.ReadTokens, want) {
		t.Errorf("read tokens = %v, want %v", cfg.Auth.ReadTokens, want)
	}
	if want := []string{"full"}; !slices.Equal(cfg.Auth.APITokens, want) {
		t.Errorf("api tokens = %v, want %v", cfg.Auth.APITokens, want)
	}
}

func TestPortalURL(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://wtc.example.com": true, "http://localhost:8080/wtc/": true,
		"wtc.example.com": false, "https://": false, "ftp://wtc.example.com": false,
	} {
		cfg, err := Load(writeFile(t, "server:\n  portal_url: "+in+"\n"), false)
		if (err == nil) != ok {
			t.Errorf("%s: %v", in, err)
		}
		if ok && cfg.Server.PortalURL != in {
			t.Errorf("portal url = %q, want %q", cfg.Server.PortalURL, in)
		}
	}
	t.Setenv("WTC_PORTAL_URL", "https://env.example.com")
	if cfg, err := Load(writeFile(t, "server:\n  portal_url: https://file.example.com\n"), false); err != nil || cfg.Server.PortalURL != "https://env.example.com" {
		t.Errorf("WTC_PORTAL_URL didn't win: %v", err)
	}
}

func TestBaseURL(t *testing.T) {
	for _, source := range []string{"github", "gitlab"} {
		for in, ok := range map[string]bool{"https://git.acme.example": true, "http://localhost:3000/gitlab/": true, "git.acme.example": false} {
			cfg, err := Load(writeFile(t, "sources:\n  "+source+":\n    base_url: "+in+"\n"), false)
			if (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "sources."+source+".base_url") {
				t.Errorf("%s %s: %v", source, in, err)
			}
			if ok && !slices.Contains([]string{cfg.Sources.GitHub.BaseURL, cfg.Sources.GitLab.BaseURL}, in) {
				t.Errorf("%s: %s is gone", source, in)
			}
		}
	}
	t.Setenv("WTC_GH_BASE_URL", "https://env.example.com")
	if cfg, err := Load(writeFile(t, "{}\n"), false); err != nil || cfg.Sources.GitHub.BaseURL != "https://env.example.com" {
		t.Errorf("WTC_GH_BASE_URL: %v", err)
	}
}

func TestOverdueIgnore(t *testing.T) {
	cfg, err := Load(writeFile(t, "overdue:\n  ignore:\n    - {service: docs, check: waiting}\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	if got := NewView(cfg).Overdue.Ignore; len(got) != 1 || got[0].Service != "docs" || got[0].Check != "waiting" {
		t.Errorf("view = %+v", got)
	}
	for _, bad := range []string{"{}", "{check: late}"} {
		if _, err := Load(writeFile(t, "overdue:\n  ignore: ["+bad+"]\n"), false); err == nil {
			t.Errorf("%s is accepted", bad)
		}
	}
	def := Default()
	if got := NewView(&def).Overdue.Ignore; got == nil || len(got) != 0 {
		t.Errorf("unset ignore = %#v, want an empty list", got)
	}
}

func TestPreviewEnvs(t *testing.T) {
	for yaml, want := range map[string]string{
		"":                                "pr-*",
		"preview_envs: []":                "",
		"preview_envs: [feat-*, 'lab-?']": "feat-* lab-?",
	} {
		cfg, err := Load(writeFile(t, yaml), false)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(cfg.PreviewEnvs, " "); got != want && (yaml != "" || !strings.HasPrefix(got, want)) {
			t.Errorf("%q: %q, want %q", yaml, got, want)
		}
	}
	for _, yaml := range []string{"preview_envs: ['*']", "preview_envs: ['']"} {
		if _, err := Load(writeFile(t, yaml), false); err == nil || !strings.Contains(err.Error(), "preview_envs") {
			t.Errorf("%q: %v", yaml, err)
		}
	}
}

func TestMigrationFiles(t *testing.T) {
	cfg, err := Load(writeFile(t, "migration_files: ['schema/**', '!legacy/**']"), false)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(NewView(cfg).MigrationFiles, " "); got != "schema/** !legacy/**" {
		t.Errorf("shows %q", got)
	}
	if _, err := Load(writeFile(t, "migration_files: ['schema/**', '!']"), false); err == nil || !strings.Contains(err.Error(), "migration_files[1]") {
		t.Errorf("an entry without files: %v", err)
	}
}

// Only the rules matter, so nothing else has to be right, such as a secret's variable.
func TestReadRules(t *testing.T) {
	read := func(text string) ([]normalize.Rule, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "wtc.yaml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return ReadRules(path)
	}
	want := []normalize.Rule{{Match: normalize.RuleMatch{Cluster: "eu", Paths: []string{"a/**"}}, Set: normalize.RuleSet{Env: "prod"}}}
	for name, text := range map[string]string{
		"a config file":        "auth: { api_tokens: [\"${NOT_SET_ANYWHERE}\"] }\nrules:\n  - { match: { cluster: eu, paths: [a/**] }, set: { env: prod } }\n",
		"values for the chart": "image: { tag: x }\nconfig:\n  rules:\n    - match: { cluster: eu, paths: [a/**] }\n      set: { env: prod }\n",
	} {
		if got, err := read(text); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if got, err := read("rules: []\n"); err != nil || len(got) != 0 {
		t.Errorf("without rules: %+v, %v", got, err)
	}
	for text, want := range map[string]string{
		"server: {}\n": "no list of rules, at the top or under config",
		"":             "no list of rules, at the top or under config",
		"rules: [{ match: { clusters: eu }, set: { env: prod } }]": "clusters", // would match everything
		"rules: [\n": "yaml",
	} {
		if _, err := read(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
	if _, err := ReadRules("nowhere.yaml"); err == nil {
		t.Error("no error for a missing file")
	}
}

func TestDigestSchedule(t *testing.T) {
	const hook = "digest:\n  slack_webhook: https://hooks.slack.com/x\n"
	for file, want := range map[string]string{
		"auth: {}\n": "",
		hook:         "09:00 UTC",
		hook + "  at: [21:30, \"9:00\"]\n  timezone: Europe/Lisbon\n": "21:30 09:00 Europe/Lisbon",
		hook + "  at: [25:00]\n":      "error: digest.at",
		hook + "  timezone: Lisbon\n": "error: digest.timezone",
		"digest: {at: [\"09:00\"]}\n": "error: digest.slack_webhook",
	} {
		cfg, err := Load(writeFile(t, file), false)
		if what, bad := strings.CutPrefix(want, "error: "); bad {
			if err == nil || !strings.Contains(err.Error(), what) {
				t.Errorf("%s: %v", file, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		at, zone, err := cfg.Digest.Schedule()
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, a := range at {
			got += a.Format("15:04 ")
		}
		if got != "" {
			got += zone.String()
		}
		if v := NewView(cfg).Digest; got != want || v.Enabled != (want != "") {
			t.Errorf("%s: %q, view %+v", file, got, v)
		}
	}
}
