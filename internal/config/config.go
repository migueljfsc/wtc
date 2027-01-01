// Package config loads the single wtc.yaml configuration file, expands
// ${VAR} references from the environment, and applies WTC_* env overrides.
// Hand-rolled on purpose: no viper/koanf, one YAML file plus WTC_* overrides.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/migueljfsc/wtc/internal/catalog"
	"github.com/migueljfsc/wtc/internal/dsn"
	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/ingest/mapping"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/notify"
	"github.com/migueljfsc/wtc/internal/query"
)

// Duration wraps time.Duration with YAML support for "60s"/"10m" strings.
type Duration time.Duration

// UnmarshalYAML implements yaml.Unmarshaler.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var s string
	if err := value.Decode(&s); err != nil {
		return fmt.Errorf("duration must be a string like \"60s\": %w", err)
	}
	parsed, err := parseDuration(s)
	if err != nil {
		return fmt.Errorf("parse duration %q: %w", s, err)
	}
	*d = Duration(parsed)
	return nil
}

// parseDuration extends time.ParseDuration (ns…h) with standalone day ("d")
// and week ("w") suffixes, so retention windows read as "180d"/"2w" instead of
// "4320h". Composite forms like "1d12h" are not supported — d/w must stand
// alone; everything else delegates unchanged.
func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if n, ok := strings.CutSuffix(s, "d"); ok {
		if f, err := strconv.ParseFloat(n, 64); err == nil {
			return time.Duration(f * 24 * float64(time.Hour)), nil
		}
	}
	if n, ok := strings.CutSuffix(s, "w"); ok {
		if f, err := strconv.ParseFloat(n, 64); err == nil {
			return time.Duration(f * 7 * 24 * float64(time.Hour)), nil
		}
	}
	return time.ParseDuration(s)
}

// Std returns the underlying time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

// Server holds the serve daemon settings. Fields are added with the code that
// reads them — dead config surface is a silent-no-op trap for operators.
type Server struct {
	Listen     string `yaml:"listen"`
	DB         string `yaml:"db"`
	CaptureDir string `yaml:"capture_dir"` // non-empty => dump raw ingest bodies (dev only)
	PortalURL  string `yaml:"portal_url"`  // where people open the portal; notifications link to it
}

// Auth holds the static bearer tokens. An api_token can do everything; a
// read_token can look at everything but not change rules, post events or download
// a backup.
type Auth struct {
	APITokens  []string `yaml:"api_tokens"`
	ReadTokens []string `yaml:"read_tokens"`
}

// Storage backends.
const (
	BackendSQLite   = dsn.SQLite
	BackendPostgres = dsn.Postgres
	BackendMySQL    = dsn.MySQL
)

// Storage selects the storage backend. Default sqlite keeps using
// server.db as the file path — the single-binary story. The others
// require DSN and make the serve pod stateless; DSN carries credentials, so
// inject it via ${VAR}/secretRef, never a plain value in a committed file.
type Storage struct {
	Backend string `yaml:"backend"` // "sqlite" (default) | "postgres" | "mysql", which is for MariaDB, too
	DSN     string `yaml:"dsn"`     // address of the database; required unless backend=sqlite
}

// GitHub configures the GitHub ingest paths (SPEC §2). The poller is the
// primary path for private deployments; webhooks need a public endpoint.
type GitHub struct {
	BaseURL       string   `yaml:"base_url"`       // of GitHub Enterprise, where people open it; empty = https://github.com
	WebhookSecret string   `yaml:"webhook_secret"` // enables /ingest/github HMAC verification
	APIToken      string   `yaml:"api_token"`      // enables the poller + PR-diff enrichment
	PollInterval  Duration `yaml:"poll_interval"`  // 0 disables the poller (webhook-only mode)
	Repos         []string `yaml:"repos"`          // poller scope, owner/name; empty = every repo the token can access
	Backfill      Duration `yaml:"backfill"`       // first-poll history window (default 24h); GitHub retains runs ~90d
}

// PollerEnabled reports whether serve polls GitHub. No repos means every repo
// the token can access.
func (g GitHub) PollerEnabled() bool { return g.APIToken != "" && g.PollInterval.Std() > 0 }

// GitLab configures the GitLab ingest paths (SPEC §2) — the SCM/CI-axis
// neutrality peer of GitHub. The poller is the primary path for private
// deployments; the webhook needs a public endpoint. BaseURL targets
// self-managed instances (empty = gitlab.com).
type GitLab struct {
	BaseURL       string   `yaml:"base_url"`       // instance root; empty = https://gitlab.com
	WebhookSecret string   `yaml:"webhook_secret"` // enables /ingest/gitlab X-Gitlab-Token verification
	APIToken      string   `yaml:"api_token"`      // enables the poller + MR-diff enrichment (PRIVATE-TOKEN)
	PollInterval  Duration `yaml:"poll_interval"`  // 0 disables the poller (webhook-only mode)
	Projects      []string `yaml:"projects"`       // poller scope, group/service paths (no auto-discovery)
	Backfill      Duration `yaml:"backfill"`       // first-poll history window (default 24h)
}

// PollerEnabled reports whether serve polls GitLab, which needs projects to be
// listed: there is no auto-discovery.
func (g GitLab) PollerEnabled() bool {
	return g.APIToken != "" && g.PollInterval.Std() > 0 && len(g.Projects) > 0
}

// LongestPoll is how often the slowest poller looks, 0 if there is none.
func (s Sources) LongestPoll() time.Duration {
	var longest time.Duration
	if s.GitHub.PollerEnabled() {
		longest = s.GitHub.PollInterval.Std()
	}
	if s.GitLab.PollerEnabled() {
		longest = max(longest, s.GitLab.PollInterval.Std())
	}
	return longest
}

// Flux configures the notification-controller ingest path (SPEC §2).
type Flux struct {
	HMACKey           string   `yaml:"hmac_key"`           // generic-hmac provider shared key
	SuppressionWindow Duration `yaml:"suppression_window"` // drop repeats of (object,revision,reason) inside this window
	// Scope is the ingest allow/deny list (raw facts: namespace, object_name,
	// object_kind, cluster). Empty = ingest every reconcile. Deny wins over
	// allow; validated/compiled at config load.
	Scope normalize.ScopeFilter `yaml:"scope"`
}

// ArgoCD configures the notifications-controller webhook ingest path
// (SPEC §2). Argo's notification templates can't HMAC-sign the body
// like Flux's generic-hmac provider, so auth is a static shared secret sent
// as the X-WTC-Token header (see docs/setup/argocd-notifications.yaml).
type ArgoCD struct {
	WebhookSecret     string   `yaml:"webhook_secret"`     // static shared secret, X-WTC-Token header
	SuppressionWindow Duration `yaml:"suppression_window"` // drop repeats of (app,revision,phase|health) inside this window
	// Scope is the ingest allow/deny list (raw facts: namespace, object_name
	// [=app], object_kind, project). Empty = ingest every notification. Deny
	// wins over allow; validated/compiled at config load.
	Scope normalize.ScopeFilter `yaml:"scope"`
}

// Sources groups per-source ingest configuration.
type Sources struct {
	GitHub   GitHub            `yaml:"github"`
	GitLab   GitLab            `yaml:"gitlab"`
	Flux     Flux              `yaml:"flux"`
	ArgoCD   ArgoCD            `yaml:"argocd"`
	Webhooks []mapping.Webhook `yaml:"webhooks"` // config-declared mapping webhooks
}

// Metrics configures the Prometheus exposition surface. /metrics on the
// main listener is always on and bearer-authed. Listen
// optionally opens a SECOND, UNAUTHENTICATED listener serving only /metrics —
// for in-cluster scrapes without a token. Never expose that listener publicly:
// the metrics name services, versions and repos. It is meant to stay behind a
// NetworkPolicy.
type Metrics struct {
	Listen string `yaml:"listen"` // e.g. ":9091"; empty disables the extra listener
}

// Digest configures the handoff that serve posts to Slack, if it has a webhook to post to.
type Digest struct {
	SlackWebhook string   `yaml:"slack_webhook"` // incoming-webhook URL (secret; use ${VAR})
	At           []string `yaml:"at"`            // times of day; 09:00 if there are none
	Timezone     string   `yaml:"timezone"`      // such as Europe/Lisbon; UTC if empty
	OmitReason   bool     `yaml:"omit_reason"`   // leaves out why something failed, as for notifications
}

// Schedule is when to post: times of day in a time zone. There are none without a webhook.
func (d Digest) Schedule() (at []time.Time, zone *time.Location, err error) {
	if d.SlackWebhook == "" {
		if len(d.At) > 0 {
			return nil, nil, errors.New("digest.at is set, but there is no digest.slack_webhook to post to")
		}
		return nil, time.UTC, nil
	}
	if zone, err = time.LoadLocation(d.Timezone); err != nil {
		return nil, nil, fmt.Errorf("digest.timezone %q must be a name like Europe/Lisbon", d.Timezone)
	}
	for _, s := range d.times() {
		t, err := time.Parse("15:04", s)
		if err != nil {
			return nil, nil, fmt.Errorf("digest.at %q must be a time of day like 09:00", s)
		}
		at = append(at, t)
	}
	return at, zone, nil
}

func (d Digest) times() []string {
	if len(d.At) == 0 {
		return []string{"09:00"}
	}
	return d.At
}

// Retention configures the prune job (SPEC §8). Opt-in: the whole job is
// disabled unless Keep is set, so a fresh operator never gets silent
// auto-deletion. Previews (Config.PreviewEnvs) can be kept for a shorter time.
type Retention struct {
	Keep        Duration `yaml:"keep"`         // 0 disables the whole job
	PreviewKeep Duration `yaml:"preview_keep"` // 0 => same as Keep
	Interval    Duration `yaml:"interval"`     // run cadence; default defaultRetentionInterval
}

const defaultRetentionInterval = Duration(24 * time.Hour)

// Effective fills in the defaults of everything left unset.
func (r Retention) Effective() Retention {
	if r.PreviewKeep <= 0 {
		r.PreviewKeep = r.Keep
	}
	if r.Interval <= 0 {
		r.Interval = defaultRetentionInterval
	}
	return r
}

// Catalog configures the service→owner lookup. Sources are scanned in a fixed
// priority order (backstage > datadog > services > codeowners); the first
// non-empty owner per service wins. Files are read by `wtc serve` at startup,
// not by CLI clients. Empty => owner is never inferred.
type Catalog struct {
	Sources []catalog.Source `yaml:"sources"`
}

// Config is the full wtc.yaml.
type Config struct {
	Server      Server           `yaml:"server"`
	Storage     Storage          `yaml:"storage"` // backend selection; default sqlite
	Auth        Auth             `yaml:"auth"`
	Sources     Sources          `yaml:"sources"`
	Rules       []normalize.Rule `yaml:"rules"`        // ordered env/service inference rules (SPEC §3)
	TagPatterns []string         `yaml:"tag_patterns"` // more ways to find the commit in an image tag (SPEC §2)
	// ImagePatterns are more ways to write an image version in a pull request.
	ImagePatterns []enrich.ImagePattern `yaml:"image_patterns"`
	// MigrationFiles are globs of the files that hold database migrations, on top of
	// those that the usual tools have; a "!" in front takes some out.
	MigrationFiles []string  `yaml:"migration_files"`
	Catalog        Catalog   `yaml:"catalog"`   // optional service→owner lookup
	Digest         Digest    `yaml:"digest"`    // optional scheduled Slack digest
	Retention      Retention `yaml:"retention"` // optional prune job (SPEC §8)
	Metrics        Metrics   `yaml:"metrics"`   // Prometheus exposition
	// EnvOrder is the order changes are promoted in, first env to last. The
	// portal sorts by it, and the last env is where changes are heading. Empty =
	// the portal goes by well-known names (dev, staging, prod, ...).
	EnvOrder []string `yaml:"env_order"`
	// PreviewEnvs are globs (* and ?) of the environments made for a pull request.
	// The matrix, DORA, handoff and overdue leave them out, and the portal shows
	// them apart.
	PreviewEnvs model.Previews `yaml:"preview_envs"`
	// Notifications are the outbound subscriptions: glob match over stored
	// events → sink (slack | webhook | grafana-annotation). Schema lives in
	// internal/notify, mirroring the mapping.Webhook pattern.
	Notifications []notify.Subscription `yaml:"notifications"`
	Overdue       Overdue               `yaml:"overdue"`
}

// Overdue tunes what counts as overdue.
type Overdue struct {
	// Ignore hides the items that match, for things that are late on purpose.
	Ignore []query.OverdueIgnore `yaml:"ignore"`
}

// Default returns the config used when no file or overrides are present.
func Default() Config {
	return Config{
		Server: Server{
			Listen: ":8484",
			DB:     "./wtc.db",
		},
		Storage: Storage{
			Backend: BackendSQLite,
		},
		PreviewEnvs: model.DefaultPreviews,
		Sources: Sources{
			GitHub: GitHub{
				PollInterval: Duration(60 * time.Second),
				Backfill:     Duration(24 * time.Hour),
			},
			GitLab: GitLab{
				PollInterval: Duration(60 * time.Second),
				Backfill:     Duration(24 * time.Hour),
			},
			Flux: Flux{
				SuppressionWindow: Duration(10 * time.Minute),
			},
			ArgoCD: ArgoCD{
				SuppressionWindow: Duration(10 * time.Minute),
			},
		},
	}
}

// varPattern matches ${VAR} only — a bare $ (e.g. in a regex) is left alone.
var varPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// commentIndex returns the byte offset of the YAML comment on a line, or
// len(line) if there is none. A '#' starts a comment only when it is at the
// line start or preceded by whitespace, and not inside quotes — enough to
// tell a real ${VAR} reference from one sitting in a comment.
func commentIndex(line []byte) int {
	var inSingle, inDouble bool
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
				return i
			}
		}
	}
	return len(line)
}

// expandVars substitutes ${VAR} from the environment. Referencing an UNSET
// variable is an error: silently expanding to "" turns `db: ${WTC_DB_PATH}`
// into an ephemeral temp database and the ledger vanishes on restart. A
// variable explicitly set to the empty string is allowed (e.g. optional
// tokens, which Load filters out).
//
// Runs line-by-line and ignores the comment portion of each line, so a
// commented-out example like `#   api_token: ${WTC_GH_API_TOKEN}` is not
// treated as a live reference (that would make disabling a source by
// commenting it out fail with a confusing "unset variable" error).
func expandVars(raw []byte) ([]byte, error) {
	var missing []string
	replace := func(code []byte) []byte {
		return varPattern.ReplaceAllFunc(code, func(m []byte) []byte {
			name := string(m[2 : len(m)-1]) // strip "${" and "}"
			val, ok := os.LookupEnv(name)
			if !ok {
				missing = append(missing, name)
			}
			return []byte(val)
		})
	}

	lines := bytes.Split(raw, []byte("\n"))
	for i, line := range lines {
		c := commentIndex(line)
		lines[i] = append(replace(line[:c]), line[c:]...) // comment part kept verbatim
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("config references unset environment variable(s): %s", strings.Join(missing, ", "))
	}
	return bytes.Join(lines, []byte("\n")), nil
}

// Load reads path, expands ${VAR}, unmarshals over defaults, then applies
// WTC_* env overrides. When optional is true a missing file is not an error
// (defaults + env are used).
func Load(path string, optional bool) (*Config, error) {
	cfg := Default()

	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		expanded, err := expandVars(raw)
		if err != nil {
			return nil, fmt.Errorf("config %s: %w", path, err)
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(expanded, &doc); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
		if unknown := unknownKeys(&doc, reflect.TypeFor[Config]()); len(unknown) > 0 {
			return nil, fmt.Errorf("config %s has settings that wtc doesn't know:\n  %s", path, strings.Join(unknown, "\n  "))
		}
		if err := doc.Decode(&cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	case os.IsNotExist(err) && optional:
		// fall through to defaults + env
	default:
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}

	applyEnvOverrides(&cfg)

	// Drop tokens that are empty strings so an intentionally-empty ${VAR}
	// cannot become an accept-anything credential.
	empty := func(t string) bool { return t == "" }
	cfg.Auth.APITokens = slices.DeleteFunc(cfg.Auth.APITokens, empty)
	cfg.Auth.ReadTokens = slices.DeleteFunc(cfg.Auth.ReadTokens, empty)

	if cfg.Server.Listen == "" {
		return nil, fmt.Errorf("config %s: server.listen must not be empty", path)
	}
	if cfg.Server.DB == "" {
		return nil, fmt.Errorf("config %s: server.db must not be empty", path)
	}
	// Storage backend: fail fast on a typo'd backend or one without its
	// DSN — a silently-wrong storage config must never reach Open.
	switch cfg.Storage.Backend {
	case "", BackendSQLite:
		cfg.Storage.Backend = BackendSQLite
		if cfg.Storage.DSN != "" { // or everything would go to a file that nobody asked for
			return nil, fmt.Errorf("config %s: storage.dsn goes with storage.backend: postgres or mysql; the file of SQLite is server.db", path)
		}
	case BackendPostgres, BackendMySQL:
		if cfg.Storage.DSN == "" {
			return nil, fmt.Errorf("config %s: storage.backend=%s requires storage.dsn", path, cfg.Storage.Backend)
		}
		if kind := dsn.Backend(cfg.Storage.DSN); kind != cfg.Storage.Backend {
			return nil, fmt.Errorf("config %s: storage.backend is %s, but storage.dsn is the address of a %s database", path, cfg.Storage.Backend, kind)
		}
	default:
		return nil, fmt.Errorf("config %s: storage.backend must be sqlite, postgres or mysql (which is for MariaDB, too), got %q", path, cfg.Storage.Backend)
	}

	// An env listed twice has no single place in the order. The portal ignores
	// case, so this does too.
	seen := map[string]bool{}
	for i, env := range cfg.EnvOrder {
		key := strings.ToLower(env)
		if key == "" || seen[key] {
			return nil, fmt.Errorf("config %s: env_order[%d] %q is empty or listed twice", path, i, env)
		}
		seen[key] = true
	}
	if _, err := normalize.NewMigrationFiles(cfg.MigrationFiles); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	if slices.Contains(cfg.PreviewEnvs, "") || slices.Contains(cfg.PreviewEnvs, "*") {
		return nil, fmt.Errorf("config %s: preview_envs must name previews; an empty entry or \"*\" doesn't", path)
	}

	for _, a := range []struct{ key, url, like string }{
		{"server.portal_url", cfg.Server.PortalURL, "https://wtc.example.com"},
		{"sources.github.base_url", cfg.Sources.GitHub.BaseURL, "https://github.example.com"},
		{"sources.gitlab.base_url", cfg.Sources.GitLab.BaseURL, "https://gitlab.example.com"},
	} {
		if a.url == "" {
			continue
		}
		parsed, err := url.Parse(a.url)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
			return nil, fmt.Errorf("config %s: %s %q must be a full address like %s", path, a.key, a.url, a.like)
		}
	}

	// Backfill windows must be positive — a negative window would poll the
	// future; zero falls back to the 24h default at poller construction.
	if cfg.Sources.GitHub.Backfill.Std() < 0 || cfg.Sources.GitLab.Backfill.Std() < 0 {
		return nil, fmt.Errorf("config %s: sources.*.backfill must not be negative", path)
	}

	// Poller scope globs: compile up front — a bad pattern must fail
	// startup, never become a silently-empty scope. GitLab patterns
	// additionally need a static namespace prefix: that prefix is the bounded
	// discovery call, and unscoped listing is not supported there. GitHub
	// accepts any glob — its discovery is already bounded by token
	// affiliation, so a pattern only ever filters.
	for _, r := range cfg.Sources.GitHub.Repos {
		if !normalize.IsGlob(r) {
			continue
		}
		if _, err := normalize.CompileGlob(r); err != nil {
			return nil, fmt.Errorf("config %s: sources.github.repos %q: %w", path, r, err)
		}
	}
	for _, pr := range cfg.Sources.GitLab.Projects {
		if !normalize.IsGlob(pr) {
			continue
		}
		if _, err := normalize.CompileGlob(pr); err != nil {
			return nil, fmt.Errorf("config %s: sources.gitlab.projects %q: %w", path, pr, err)
		}
		if _, ok := normalize.ScopeNamespace(pr); !ok {
			return nil, fmt.Errorf("config %s: sources.gitlab.projects glob %q needs a static namespace prefix (e.g. my-group/*) — unscoped discovery is not supported on gitlab", path, pr)
		}
	}

	// Notifications: compile up front — a bad sink shape or glob must
	// fail startup, never a delivery.
	if _, err := notify.Compile(cfg.Notifications); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}

	if _, _, err := cfg.Digest.Schedule(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}

	if _, err := query.CompileOverdueIgnore(cfg.Overdue.Ignore); err != nil {
		return nil, fmt.Errorf("config %s: overdue.%w", path, err)
	}

	// Flux/ArgoCD ingest scope (allow/deny): compile the globs up front so a
	// bad pattern or an empty (match-everything) entry fails startup instead of
	// silently dropping — or admitting — every event.
	if _, err := cfg.Sources.Flux.Scope.Compile(); err != nil {
		return nil, fmt.Errorf("config %s: sources.flux.scope: %w", path, err)
	}
	if _, err := cfg.Sources.ArgoCD.Scope.Compile(); err != nil {
		return nil, fmt.Errorf("config %s: sources.argocd.scope: %w", path, err)
	}

	// Catalog sources: validate shape up front (type known, path set, codeowners
	// carries a repo). The files themselves are read by serve, not here — a CLI
	// client need not have the catalog on disk.
	for i, cs := range cfg.Catalog.Sources {
		if !slices.Contains(catalog.ValidTypes, cs.Type) {
			return nil, fmt.Errorf("config %s: catalog.sources[%d].type %q invalid (want one of %s)",
				path, i, cs.Type, strings.Join(catalog.ValidTypes, ", "))
		}
		if cs.Path == "" {
			return nil, fmt.Errorf("config %s: catalog.sources[%d] needs a path", path, i)
		}
		if cs.Type == "codeowners" && cs.Repo == "" {
			return nil, fmt.Errorf("config %s: catalog.sources[%d] (codeowners) needs `repo`", path, i)
		}
	}

	return &cfg, nil
}

// applyEnvOverrides maps WTC_* variables onto config fields. Explicit table,
// extended as new sections land.
func applyEnvOverrides(cfg *Config) {
	set := func(target *string, key string) {
		if v, ok := os.LookupEnv(key); ok {
			*target = v
		}
	}
	set(&cfg.Server.Listen, "WTC_SERVER_LISTEN")
	set(&cfg.Server.DB, "WTC_SERVER_DB")
	set(&cfg.Server.CaptureDir, "WTC_SERVER_CAPTURE_DIR")
	set(&cfg.Server.PortalURL, "WTC_PORTAL_URL")
	set(&cfg.Storage.Backend, "WTC_STORAGE_BACKEND")
	set(&cfg.Storage.DSN, "WTC_STORAGE_DSN")
	set(&cfg.Sources.GitHub.BaseURL, "WTC_GH_BASE_URL")
	set(&cfg.Sources.GitHub.APIToken, "WTC_GH_API_TOKEN")
	set(&cfg.Sources.GitHub.WebhookSecret, "WTC_GH_WEBHOOK_SECRET")
	set(&cfg.Sources.GitLab.APIToken, "WTC_GITLAB_API_TOKEN")
	set(&cfg.Sources.GitLab.WebhookSecret, "WTC_GITLAB_WEBHOOK_SECRET")
	set(&cfg.Sources.GitLab.BaseURL, "WTC_GITLAB_BASE_URL")
	set(&cfg.Sources.Flux.HMACKey, "WTC_FLUX_HMAC_KEY")
	set(&cfg.Sources.ArgoCD.WebhookSecret, "WTC_ARGOCD_WEBHOOK_SECRET")
	set(&cfg.Digest.SlackWebhook, "WTC_SLACK_WEBHOOK")
	set(&cfg.Metrics.Listen, "WTC_METRICS_LISTEN")

	addToken := func(tokens *[]string, key string) {
		if v := os.Getenv(key); v != "" && !slices.Contains(*tokens, v) {
			*tokens = append(*tokens, v)
		}
	}
	addToken(&cfg.Auth.APITokens, "WTC_API_TOKEN")
	addToken(&cfg.Auth.ReadTokens, "WTC_READ_TOKEN")
}
