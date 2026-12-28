package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

// RetentionScheduler prunes events past their retention cutoff on a fixed
// interval. Simple ticker like DigestScheduler — a low-traffic self-hosted
// tool needs no calendar scheduling.
type RetentionScheduler struct {
	store       *store.Store
	keep        time.Duration
	previewKeep time.Duration
	previews    model.Previews
	interval    time.Duration
	log         *slog.Logger
}

// NewRetentionScheduler returns nil (disabled) unless keep is positive.
// The other settings come with their defaults filled in (config.Retention).
func NewRetentionScheduler(st *store.Store, keep, previewKeep, interval time.Duration, previews model.Previews, log *slog.Logger) *RetentionScheduler {
	if keep <= 0 {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	return &RetentionScheduler{
		store:       st,
		keep:        keep,
		previewKeep: previewKeep,
		previews:    previews,
		interval:    interval,
		log:         log,
	}
}

// Run prunes once on start (cleans stale rows at boot; idempotent, so a box
// that restarts often still gets pruned) then every interval until ctx is
// cancelled.
func (r *RetentionScheduler) Run(ctx context.Context) {
	r.log.Info("retention scheduler started",
		"keep", r.keep, "preview_keep", r.previewKeep,
		"previews", r.previews, "interval", r.interval)
	r.prune(ctx)
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.prune(ctx)
		}
	}
}

func (r *RetentionScheduler) prune(ctx context.Context) {
	now := time.Now()
	needed, err := query.Needed(ctx, r.store, now.Add(-r.keep))
	if err != nil {
		r.log.Error("retention: find what is needed", "error", err)
		return
	}
	res, err := r.store.Retain(ctx, now, r.keep, r.previewKeep, r.previews, needed)
	if err != nil {
		r.log.Error("retention: prune", "error", err)
		return
	}
	metrics.RetentionDeleted.Add(float64(res.DeletedNormal + res.DeletedPreviews))
	metrics.RetentionLastSuccess.SetToCurrentTime()
	if res.DeletedNormal > 0 || res.DeletedPreviews > 0 {
		r.log.Info("retention: pruned",
			"normal", res.DeletedNormal, "previews", res.DeletedPreviews)
	}
}
