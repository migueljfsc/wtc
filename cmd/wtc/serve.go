package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"
	_ "time/tzdata" // the image has no time zones

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/catalog"
	"github.com/migueljfsc/wtc/internal/config"
	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/ingest/github"
	"github.com/migueljfsc/wtc/internal/ingest/gitlab"
	"github.com/migueljfsc/wtc/internal/ingest/mapping"
	"github.com/migueljfsc/wtc/internal/ingest/poll"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/notify"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/server"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/web"
)

func newServeCmd() *cobra.Command {
	var configPath, captureDir string

	cmd := &cobra.Command{
		Use:   "serve",
		Args:  noArgs,
		Short: "Run the wtc daemon (ingest HTTP + query API)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			// A config file is optional unless --config was given explicitly.
			explicit := cmd.Flags().Changed("config")
			return runServe(configPath, !explicit, captureDir)
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "wtc.yaml", "path to wtc.yaml")
	cmd.Flags().StringVar(&captureDir, "capture-dir", "", "dump raw ingest bodies here for fixture capture (dev only; overrides server.capture_dir)")
	return cmd
}

const (
	// readHeaderTimeout and idleTimeout keep slow or forgotten clients from
	// holding connections. There is no write timeout on purpose: live streams,
	// exports and backups take as long as they need.
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 2 * time.Minute
	shutdownTimeout   = 10 * time.Second
)

func runServe(configPath string, configOptional bool, captureDir string) error {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	cfg, err := config.Load(configPath, configOptional)
	if err != nil {
		return err
	}
	if captureDir != "" {
		cfg.Server.CaptureDir = captureDir
	}
	if cfg.Server.CaptureDir != "" {
		log.Warn("capture mode ON — raw ingest bodies are written to disk", "dir", cfg.Server.CaptureDir)
	}
	if len(cfg.Auth.APITokens) == 0 {
		log.Warn("no api_tokens configured — nothing can post to /ingest/generic or change rules")
	}
	if len(cfg.Auth.APITokens)+len(cfg.Auth.ReadTokens) == 0 {
		log.Warn("no tokens configured at all — /api/* will reject all requests")
	}
	for _, t := range cfg.Auth.ReadTokens {
		if slices.Contains(cfg.Auth.APITokens, t) {
			log.Warn("a token is in both auth.api_tokens and auth.read_tokens — it is NOT read-only")
			break
		}
	}

	st, err := openStore(cfg, log)
	if err != nil {
		return err
	}
	if err := serve(cfg, st, log); err != nil {
		_ = st.Close()
		return err
	}
	if err := st.Close(); err != nil {
		return fmt.Errorf("close store: %w", err)
	}
	return nil
}

func openStore(cfg *config.Config, log *slog.Logger) (*store.Store, error) {
	log.Info("storage backend", "backend", cfg.Storage.Backend)
	if cfg.Storage.Backend != config.BackendSQLite {
		return store.Connect(cfg.Storage.Backend, cfg.Storage.DSN) // the serve pod is stateless
	}
	if err := os.MkdirAll(filepath.Dir(cfg.Server.DB), 0o750); err != nil {
		return nil, fmt.Errorf("create db directory: %w", err)
	}
	return store.Open(cfg.Server.DB)
}

// serve runs the daemon until it is told to stop or a listener fails.
func serve(cfg *config.Config, st *store.Store, log *slog.Logger) error {
	opts, err := serverOptions(cfg, log)
	if err != nil {
		return err
	}
	// server.New applies rules edited in the portal on top of the config, so it
	// comes before anything that ingests.
	api := server.New(st, opts, log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Wired before the listener and pollers start, so no event slips past it.
	subs, err := notify.Compile(cfg.Notifications)
	if err != nil {
		return fmt.Errorf("notifications: %w", err)
	}
	if d := notify.NewDispatcher(subs, log); d != nil {
		d.Explain(api.AboutEvent, cfg.Server.PortalURL)
		d.WaitForNames(2 * cfg.Sources.LongestPoll())
		began, err := st.Began(ctx)
		if err != nil {
			return err
		}
		d.OnlyNews(began)
		st.OnChange(d.Enqueue)
		go d.Run(ctx)
		if subs.WantOverdue() {
			go api.WatchOverdue(ctx, d.EnqueueOverdue)
		}
	}
	startPollers(ctx, cfg, st, opts.Engine, opts.Images, opts.Polls, log)
	go func() {
		api.Relabel(ctx)
		startJobs(ctx, cfg, st, api, log) // retention goes by the environment
	}()

	main := newHTTPServer(cfg.Server.Listen, api.Handler())
	main.RegisterOnShutdown(api.Stop)
	servers := []*http.Server{main}
	log.Info("wtc serve listening", "addr", cfg.Server.Listen, "version", version)

	// Optional separate UNAUTHENTICATED metrics listener — for in-cluster scrapes
	// where an api_token would be over-privileged.
	if cfg.Metrics.Listen != "" {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", api.Metrics())
		servers = append(servers, newHTTPServer(cfg.Metrics.Listen, mux))
		log.Info("metrics listener (unauthenticated — keep in-cluster)", "addr", cfg.Metrics.Listen)
	}

	// Any listener that cannot bind is fatal: running without the metrics that
	// were asked for defeats the point of configuring them.
	failed := make(chan error, len(servers))
	for _, srv := range servers {
		go func() { failed <- srv.ListenAndServe() }()
	}
	select {
	case err := <-failed:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	// Stop accepting requests first so most events drain cleanly. If this times
	// out with handlers still in flight, closing the store is safe anyway —
	// stragglers get ErrStoreClosed instead of racing the writer.
	for _, srv := range servers {
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Error("http shutdown", "addr", srv.Addr, "error", err)
		}
	}
	return nil
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
	}
}

// serverOptions compiles everything in the config that can be wrong, so mistakes
// surface at startup and not on the first event.
func serverOptions(cfg *config.Config, log *slog.Logger) (server.Options, error) {
	none := server.Options{}

	// Service catalog — read once; each event's owner is stamped from it. An
	// empty catalog resolves every owner to "".
	cat, err := catalog.Load(cfg.Catalog.Sources)
	if err != nil {
		return none, fmt.Errorf("catalog: %w", err)
	}
	if len(cfg.Catalog.Sources) > 0 {
		log.Info("service catalog loaded", "sources", len(cfg.Catalog.Sources), "mappings", cat.Len())
	}

	engine, err := normalize.NewEngine(cfg.Rules, normalize.WithOwnerResolver(cat.Owner))
	if err != nil {
		return none, fmt.Errorf("rules: %w", err)
	}
	if len(cfg.Rules) == 0 {
		log.Warn("no rules configured — events will land with env=\"\" (see wtc doctor)")
	}
	tags, err := normalize.NewTagResolver(cfg.TagPatterns)
	if err != nil {
		return none, fmt.Errorf("tag_patterns: %w", err)
	}

	images, err := enrich.NewPatterns(cfg.ImagePatterns)
	if err != nil {
		return none, err
	}

	migrations, err := normalize.NewMigrationFiles(cfg.MigrationFiles)
	if err != nil {
		return none, err
	}

	// Each mapping webhook is registered as a first-class source, so it appears
	// under its own name in log, facets and doctor.
	mappers, err := mapping.Compile(cfg.Sources.Webhooks)
	if err != nil {
		return none, fmt.Errorf("mapping webhooks: %w", err)
	}
	for name := range mappers {
		model.RegisterSource(model.Source(name))
	}
	if len(mappers) > 0 {
		log.Info("mapping webhooks enabled", "count", len(mappers))
	}

	fluxScope, err := cfg.Sources.Flux.Scope.Compile()
	if err != nil {
		return none, fmt.Errorf("sources.flux.scope: %w", err)
	}
	argocdScope, err := cfg.Sources.ArgoCD.Scope.Compile()
	if err != nil {
		return none, fmt.Errorf("sources.argocd.scope: %w", err)
	}

	ignore, err := query.CompileOverdueIgnore(cfg.Overdue.Ignore)
	if err != nil {
		return none, fmt.Errorf("overdue.%w", err)
	}

	return server.Options{
		Tokens:              cfg.Auth.APITokens,
		ReadTokens:          cfg.Auth.ReadTokens,
		GitHubWebhookSecret: cfg.Sources.GitHub.WebhookSecret,
		GitLabWebhookToken:  cfg.Sources.GitLab.WebhookSecret,
		FluxHMACKey:         cfg.Sources.Flux.HMACKey,
		FluxSuppression:     cfg.Sources.Flux.SuppressionWindow.Std(),
		FluxScope:           fluxScope,
		ArgoCDWebhookToken:  cfg.Sources.ArgoCD.WebhookSecret,
		ArgoCDSuppression:   cfg.Sources.ArgoCD.SuppressionWindow.Std(),
		ArgoCDScope:         argocdScope,
		Mappers:             mappers,
		// Holders, shared with the pollers: a live rule edit re-routes every
		// ingest path.
		Engine:         normalize.NewEngineHolder(engine),
		Tags:           normalize.NewTagResolverHolder(tags),
		OwnerResolver:  cat.Owner,
		Rules:          cfg.Rules,
		TagPatterns:    cfg.TagPatterns,
		Images:         enrich.NewPatternsHolder(images),
		ImagePatterns:  cfg.ImagePatterns,
		MigrationFiles: migrations,
		Previews:       cfg.PreviewEnvs,
		CaptureDir:     cfg.Server.CaptureDir,
		Portal:         web.Portal(),
		ConfigView:     config.NewView(cfg),
		OverdueIgnore:  ignore,
		Polls:          poll.NewStatus(),
		Version:        version,
	}, nil
}

// startPollers starts the API pollers, the primary ingest for private
// deployments.
func startPollers(ctx context.Context, cfg *config.Config, st *store.Store, engine *normalize.EngineHolder, images *enrich.PatternsHolder, status *poll.Status, log *slog.Logger) {
	// repos may be empty — the poller then discovers every repo the token can access.
	if gh := cfg.Sources.GitHub; gh.PollerEnabled() {
		p := github.NewPoller(github.NewClient(gh.APIToken, github.APIAddress(gh.BaseURL)), st, engine, gh.Repos,
			gh.PollInterval.Std(), gh.Backfill.Std(), cfg.Server.CaptureDir, log)
		p.Status, p.Images = status, images
		go p.Run(ctx)
	} else {
		log.Info("github poller disabled",
			"has_token", gh.APIToken != "", "repos", len(gh.Repos), "interval", gh.PollInterval.Std())
	}
	if gl := cfg.Sources.GitLab; gl.PollerEnabled() {
		p := gitlab.NewPoller(gitlab.NewClient(gl.APIToken, gl.BaseURL), st, engine, gl.Projects,
			gl.PollInterval.Std(), gl.Backfill.Std(), cfg.Server.CaptureDir, log)
		p.Status, p.Images = status, images
		go p.Run(ctx)
	} else {
		log.Info("gitlab poller disabled",
			"has_token", gl.APIToken != "", "projects", len(gl.Projects), "interval", gl.PollInterval.Std())
	}
}

// startJobs starts the scheduled jobs that are configured: the Slack digest and
// the retention prune.
func startJobs(ctx context.Context, cfg *config.Config, st *store.Store, api *server.Server, log *slog.Logger) {
	if at, zone, err := cfg.Digest.Schedule(); err == nil && len(at) > 0 { // config.Load has checked it
		go server.NewDigestScheduler(st, api.Handoff, server.Digest{
			Webhook: cfg.Digest.SlackWebhook, At: at, Zone: zone, OmitReason: cfg.Digest.OmitReason,
		}, log).Run(ctx)
	}
	ret := cfg.Retention.Effective()
	if rs := server.NewRetentionScheduler(st, ret.Keep.Std(), ret.PreviewKeep.Std(),
		ret.Interval.Std(), cfg.PreviewEnvs, log); rs != nil {
		go rs.Run(ctx)
	}
}
