// Package server exposes the ingest and query HTTP API served by `wtc serve`.
package server

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/migueljfsc/wtc/internal/config"
	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/ingest/flux"
	"github.com/migueljfsc/wtc/internal/ingest/mapping"
	"github.com/migueljfsc/wtc/internal/ingest/poll"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/web"
)

// Options configures the HTTP surface beyond the store itself.
type Options struct {
	// Tokens are the static bearer tokens accepted everywhere bearer auth is; empty
	// means every such request is rejected.
	Tokens []string
	// ReadTokens may look at everything but not change rules, post events or
	// download a backup.
	ReadTokens []string
	// GitHubWebhookSecret enables /ingest/github HMAC verification; empty
	// means the endpoint rejects everything (fail closed).
	GitHubWebhookSecret string
	// FluxHMACKey enables /ingest/flux generic-hmac verification; empty
	// means the endpoint rejects everything (fail closed).
	FluxHMACKey string
	// ArgoCDWebhookToken enables /ingest/argocd static shared-secret
	// verification (X-WTC-Token, constant-time compare); empty means the
	// endpoint rejects everything (fail closed). Argo's notification
	// templates cannot HMAC-sign the body like Flux's generic-hmac provider.
	ArgoCDWebhookToken string
	// GitLabWebhookToken enables /ingest/gitlab static shared-secret
	// verification (X-Gitlab-Token, constant-time compare); empty means the
	// endpoint rejects everything (fail closed). GitLab does not HMAC-sign
	// webhook bodies — same auth shape as argocd.
	GitLabWebhookToken string
	// FluxSuppression drops repeats of the same flux dedup key inside this
	// window. <= 0 disables.
	FluxSuppression time.Duration
	// ArgoCDSuppression drops repeats of the same argocd suppression key
	// (app+revision+phase|health) inside this window — Argo re-notifies on
	// every resync, same trap as Flux. <= 0 disables.
	ArgoCDSuppression time.Duration
	// FluxScope / ArgoCDScope drop non-matching events at ingest by raw-fact
	// allow/deny (the push sources' analog of poller repo scope). nil permits
	// everything; the caller (serve.go) compiles these from config.
	FluxScope   *normalize.CompiledScope
	ArgoCDScope *normalize.CompiledScope
	// Engine runs the normalization rules on webhook-ingested events; nil
	// means an empty rule set. A holder so rules can be hot-reloaded —
	// the same holder must be shared with the poller.
	Engine *normalize.EngineHolder
	// Tags resolves image tags to shas for /api/where; nil means defaults.
	Tags *normalize.TagResolverHolder
	// Previews are the envs that aren't meant to last. What looks at the state of
	// things leaves them out unless they are asked for by name.
	Previews model.Previews
	// CaptureDir, when non-empty, dumps every raw ingest body to disk.
	CaptureDir string
	// CORSAllowedOrigins enables cross-origin access from the portal SPA. Empty
	// means CORS is off (no headers emitted); a single "*" allows any origin.
	CORSAllowedOrigins []string
	// Images are the user's ways to write an image version. A holder shared with
	// the pollers, like Engine; nil means none.
	Images *enrich.PatternsHolder
	// Rules and the patterns are exposed read-only at /api/v1/config (portal
	// config viewer). Display copies of what the engine/resolver were built from.
	Rules       []normalize.Rule
	TagPatterns []string
	// ImagePatterns is the display copy for Images.
	ImagePatterns []enrich.ImagePattern
	// OwnerResolver stamps each event's owning team from the service catalog;
	// nil leaves owner unset. Re-applied on every engine rebuild so rule
	// hot-reloads never drop ownership.
	OwnerResolver normalize.OwnerResolver
	// Mappers are the compiled mapping webhooks, keyed by source name;
	// nil/empty means /ingest/webhook/<name> 404s for every name.
	Mappers map[string]*mapping.Mapper
	// ConfigView is the redacted effective-config snapshot served at
	// /api/v1/config. Built by the caller (serve.go — the only holder
	// of the full config) via config.NewView, so the server never receives
	// raw secrets it doesn't already need. Static: sources config cannot
	// change without a restart.
	ConfigView config.View
	// MigrationFiles marks the changes that bring database migrations; nil knows those of
	// the usual tools.
	MigrationFiles *normalize.MigrationFiles
	// OverdueIgnore hides items from the overdue report; nil hides none.
	OverdueIgnore *query.OverdueIgnores
	// Polls says how the API pollers are doing; nil when there are none.
	Polls *poll.Status
	// Version is the build-stamped binary version served at /api/v1/version
	// (portal Settings tab). Empty renders as "dev".
	Version string
}

// Server routes ingest and query requests onto a Store.
type Server struct {
	store              *store.Store
	tokens             []string
	readTokens         []string
	webhookSecret      string
	fluxHMACKey        string
	argocdWebhookToken string
	gitlabWebhookToken string
	fluxSuppressor     *flux.Suppressor
	argocdSuppressor   *flux.Suppressor         // same window mechanism; keys are argocd-shaped
	fluxScope          *normalize.CompiledScope // ingest allow/deny; nil = permit all
	argocdScope        *normalize.CompiledScope
	engine             *normalize.EngineHolder
	ownerResolver      normalize.OwnerResolver
	tags               *normalize.TagResolverHolder
	mappers            map[string]*mapping.Mapper
	mapErrs            *sourceErrors // templates of mapping webhooks that failed
	refused            *sourceErrors // deliveries turned away
	incomplete         *sourceErrors // deliveries stored without something they should have
	previews           model.Previews
	captureDir         string
	corsOrigins        []string
	log                *slog.Logger
	mux                *http.ServeMux
	running            context.Context // until Stop
	stop               context.CancelFunc

	// Editable normalization config. fileRules/fileTags are the YAML
	// baseline; cfg* is the effective, possibly DB-overridden, snapshot served
	// at /config and mutated by the edit endpoints. cfgMu serializes edits.
	fileRules    []normalize.Rule
	fileTags     []string
	fileImages   []enrich.ImagePattern
	cfgMu        sync.Mutex
	curRules     []normalize.Rule
	curTags      []string
	curImages    []enrich.ImagePattern
	rulesFromDB  bool
	tagsFromDB   bool
	imagesFromDB bool
	images       *enrich.PatternsHolder // shared with the pollers

	labels      sync.Mutex   // held while the stored events are filed under the rules
	relabelling atomic.Int32 // how many hold or want it
	relabelWait time.Duration

	// configView is the pre-redacted effective-config snapshot;
	// immutable after New.
	configView config.View
	version    string

	overdueIgnore *query.OverdueIgnores
	migrations    *normalize.MigrationFiles
	polls         *poll.Status
	heard         heard
	metrics       http.Handler
	reconciling   sync.Mutex // held from asking the ledger about a Flux object to storing the answer
	retrying      sync.Mutex // the same for a migration
	turns         turns      // of the heavy queries
}

// New builds the HTTP surface.
func New(st *store.Store, opts Options, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	engine := opts.Engine
	if engine == nil {
		e, _ := normalize.NewEngine(nil, normalize.WithOwnerResolver(opts.OwnerResolver)) // empty rule set cannot fail
		engine = normalize.NewEngineHolder(e)
	}
	tags := opts.Tags
	if tags == nil {
		t, _ := normalize.NewTagResolver(nil) // defaults cannot fail
		tags = normalize.NewTagResolverHolder(t)
	}
	s := &Server{
		store:              st,
		tokens:             opts.Tokens,
		readTokens:         opts.ReadTokens,
		webhookSecret:      opts.GitHubWebhookSecret,
		fluxHMACKey:        opts.FluxHMACKey,
		argocdWebhookToken: opts.ArgoCDWebhookToken,
		gitlabWebhookToken: opts.GitLabWebhookToken,
		fluxSuppressor:     flux.NewSuppressor(opts.FluxSuppression),
		argocdSuppressor:   flux.NewSuppressor(opts.ArgoCDSuppression),
		fluxScope:          opts.FluxScope,
		argocdScope:        opts.ArgoCDScope,
		engine:             engine,
		ownerResolver:      opts.OwnerResolver,
		tags:               tags,
		mappers:            opts.Mappers,
		mapErrs:            newSourceErrors(),
		refused:            newSourceErrors(),
		incomplete:         newSourceErrors(),
		previews:           opts.Previews,
		captureDir:         opts.CaptureDir,
		corsOrigins:        opts.CORSAllowedOrigins,
		fileRules:          opts.Rules,
		fileTags:           opts.TagPatterns,
		curRules:           opts.Rules,
		curTags:            opts.TagPatterns,
		images:             cmp.Or(opts.Images, enrich.NewPatternsHolder(nil)),
		fileImages:         opts.ImagePatterns,
		curImages:          opts.ImagePatterns,
		configView:         opts.ConfigView,
		version:            opts.Version,
		overdueIgnore:      opts.OverdueIgnore,
		migrations:         opts.MigrationFiles,
		polls:              opts.Polls,
		log:                log,
		mux:                http.NewServeMux(),
		relabelWait:        relabelWait,
		turns:              newTurns(heavyAtOnce),
	}
	s.running, s.stop = context.WithCancel(context.Background())
	if s.version == "" {
		s.version = "dev"
	}

	// Apply any DB-backed config overrides, rebuilding + swapping the
	// engine/resolver holders before ingest starts. Failures fall back to the
	// YAML baseline (already installed) and are logged.
	s.loadConfigOverrides()
	s.metrics = s.instrument()

	// Embedded UI at the root. Registered routes below win over this
	// catch-all (Go 1.22 mux precedence), so the API is never shadowed.
	// Static assets are public; every data call they make is bearer-authed.
	s.mux.Handle("GET /", http.FileServerFS(web.FS()))

	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	// Atom feed: pull-based awareness for feed readers. Not under
	// /api (XML, not part of the JSON contract); token auth inside the
	// handler — readers can't set headers, so ?token= is accepted too.
	s.mux.HandleFunc("GET /feed", s.handleFeed)
	// OpenAPI document for the portal's typed client generator. Public, like
	// healthz — it describes the (bearer-authed) API but leaks no data.
	s.mux.HandleFunc("GET /api/openapi.json", s.handleOpenAPI)
	// Prometheus exposition. Bearer-authed: wtc may be publicly reachable
	// and /metrics names services, versions and repos. For
	// in-cluster scrapes without an api_token, serve config offers a separate
	// unauthenticated metrics listener instead.
	s.mux.Handle("GET /metrics", s.requireAccess(readAccess, s.metrics))
	s.mux.Handle("POST /ingest/generic", s.requireAccess(fullAccess, http.HandlerFunc(s.handleIngestGeneric)))
	s.mux.Handle("POST /ingest/alertmanager", s.requireAccess(fullAccess, http.HandlerFunc(s.handleIngestAlertmanager)))
	s.mux.HandleFunc("POST /ingest/github", s.handleIngestGitHub) // HMAC-verified inside
	s.mux.HandleFunc("POST /ingest/flux", s.handleIngestFlux)     // HMAC-verified inside
	s.mux.HandleFunc("POST /ingest/argocd", s.handleIngestArgoCD) // token-verified inside
	s.mux.HandleFunc("POST /ingest/gitlab", s.handleIngestGitLab) // token-verified inside
	// Mapping webhooks: one handler, per-name lookup + per-source auth.
	s.mux.HandleFunc("POST /ingest/webhook/{name}", s.handleIngestWebhook)

	// Query API. Every route is registered under both the legacy /api prefix
	// (CLI client + embedded web depend on it) and the versioned /api/v1
	// prefix (the portal SPA's client) — same handler, so the two can never
	// drift. apiRoutes() is the single source the OpenAPI drift test checks.
	for _, rt := range s.apiRoutes() {
		h := s.requireAccess(rt.needs(), rt.handler)
		s.mux.Handle(rt.method+" /api"+rt.path, h)
		s.mux.Handle(rt.method+" /api/v1"+rt.path, h)
	}

	return s
}

// apiRoute is one query-API endpoint, registered under both /api and /api/v1.
// The path is relative to the version prefix and uses Go 1.22 mux wildcards
// ({ref}), which are identical to OpenAPI path templating.
type apiRoute struct {
	method  string
	path    string
	handler http.Handler
}

// needs is the access a route asks for: a read token may only look, and a backup
// is the whole database.
func (rt apiRoute) needs() access {
	if rt.method == http.MethodGet && rt.path != "/backup" {
		return readAccess
	}
	return fullAccess
}

// apiRoutes is the authoritative list of query-API endpoints. The OpenAPI
// drift test asserts every entry here is documented in openapi.json, so a new
// route cannot ship without its contract.
func (s *Server) apiRoutes() []apiRoute {
	return []apiRoute{
		{"GET", "/events", http.HandlerFunc(s.handleListEvents)},
		{"GET", "/events/{id}", http.HandlerFunc(s.handleEvent)},
		{"POST", "/events/{id}/resolve", http.HandlerFunc(s.handleResolve)},
		{"GET", "/doctor", http.HandlerFunc(s.handleDoctor)},
		{"GET", "/where/{ref}", http.HandlerFunc(s.handleWhere)},
		{"GET", "/around", http.HandlerFunc(s.handleAround)},
		{"GET", "/blast", http.HandlerFunc(s.handleBlast)},
		{"GET", "/explain/{id}", http.HandlerFunc(s.handleExplain)},
		{"GET", "/export", http.HandlerFunc(s.handleExport)},
		{"GET", "/backup", http.HandlerFunc(s.handleBackup)},
		{"GET", "/diff", http.HandlerFunc(s.handleDiff)},
		{"GET", "/overdue", s.turns.only(s.handleOverdue)},
		{"GET", "/pending", s.turns.only(s.handlePending)},
		{"GET", "/gone", http.HandlerFunc(s.handleGone)},
		{"POST", "/gone", http.HandlerFunc(s.handlePostGone)},
		{"GET", "/handoff", s.turns.only(s.handleHandoff)},
		{"GET", "/stats/activity", http.HandlerFunc(s.handleStatsActivity)},
		{"GET", "/stats/deploys", http.HandlerFunc(s.handleStatsDeploys)},
		{"GET", "/dora", s.turns.only(s.handleDORA)},
		{"GET", "/changesets", s.turns.only(s.handleChangesets)},
		{"GET", "/facets", http.HandlerFunc(s.handleFacets)},
		{"GET", "/matrix", http.HandlerFunc(s.handleMatrix)},
		{"GET", "/config", http.HandlerFunc(s.handleConfig)},
		{"PUT", "/config/rules", http.HandlerFunc(s.handlePutRules)},
		{"POST", "/config/rules/preview", http.HandlerFunc(s.handlePreviewRules)},
		{"DELETE", "/config/rules", http.HandlerFunc(s.handleResetRules)},
		{"PUT", "/config/tag_patterns", http.HandlerFunc(s.handlePutTagPatterns)},
		{"DELETE", "/config/tag_patterns", http.HandlerFunc(s.handleResetTagPatterns)},
		{"PUT", "/config/image_patterns", http.HandlerFunc(s.handlePutImagePatterns)},
		{"DELETE", "/config/image_patterns", http.HandlerFunc(s.handleResetImagePatterns)},
		{"GET", "/stream", http.HandlerFunc(s.handleStream)},
		{"GET", "/auth/verify", http.HandlerFunc(s.handleAuthVerify)},
		{"GET", "/version", http.HandlerFunc(s.handleVersion)},
	}
}

// Handler returns the root handler (request logging, security headers, CORS).
func (s *Server) Handler() http.Handler {
	return s.logRequests(withSecurityHeaders(s.withCORS(withCompression(s.mux))))
}

// ErrorResponse is the wire shape of every error reply. Shared with the CLI
// client so the contract cannot drift.
type ErrorResponse struct {
	Error string `json:"error"`
}

func (s *Server) writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.log.Error("write response", "error", err)
	}
}

func (s *Server) writeError(w http.ResponseWriter, code int, msg string) {
	s.writeJSON(w, code, ErrorResponse{Error: msg})
}
