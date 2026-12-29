package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
)

func newRecordCmd(flags *clientFlags) *cobra.Command {
	var (
		req        generic.Request
		durationMS int64
		reason     string
	)

	cmd := &cobra.Command{
		Use:   "record",
		Args:  noArgs,
		Short: "Record a change event by hand (posts to /ingest/generic)",
		Example: `  wtc record --kind manual --env prod --service api \
    --title "rotated db credentials" --actor alice`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if req.Source == "" {
				req.Source = string(model.SourceManual)
			}
			// Default key is fresh per invocation: re-running the command
			// creates a NEW event. Pass --dedup-key for idempotent retries
			// or to update a previously recorded change.
			if req.DedupKey == "" {
				req.DedupKey = generic.LocalKey + model.NewID()
			}
			req.Actor = actorOf(cmd, "")
			if reason != "" {
				req.Details = map[string]any{"message": reason}
			}
			if cmd.Flags().Changed("duration-ms") {
				req.DurationMS = &durationMS
			}

			resp, err := flags.resolve().IngestGeneric(cmd.Context(), req)
			if err != nil {
				return err
			}
			if resp.Deduped {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "updated %s (dedup_key %s)\n", resp.ID, req.DedupKey)
			} else {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "recorded %s\n", resp.ID)
			}
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&req.Kind, "kind", "", "event kind: build|merge|push|deploy|config_change|infra_change|schema_change|rollback|removal|manual (required)")
	f.StringVar(&req.Title, "title", "", "one-line human-readable description (required)")
	f.StringVar(&req.Env, "env", "", "environment (prod, staging, dev, pr-123, ...)")
	f.StringVar(&req.Service, "service", "", "service name")
	f.StringVar(&req.Cluster, "cluster", "", "cluster name")
	f.StringVar(&req.Namespace, "namespace", "", "kubernetes namespace")
	f.String("actor", "", "who made the change (default: WTC_ACTOR, or nobody)")
	f.StringVar(&req.Ref, "ref", "", "git sha / revision")
	f.StringVar(&req.Artifact, "artifact", "", "primary artifact, e.g. registry/app:tag")
	f.StringVar(&req.Status, "status", "", "started|succeeded|failed|unknown (default unknown)")
	f.StringVar(&reason, "reason", "", "why it failed, such as an error message")
	f.StringVar(&req.TS, "ts", "", "event time, RFC3339 (default now)")
	f.StringVar(&req.URL, "url", "", "deep link into the source system")
	f.StringVar(&req.DedupKey, "dedup-key", "", "stable idempotency key; pass the same value on retries to update instead of duplicate (default: fresh local:<ulid> per invocation)")
	f.StringVar(&req.Source, "source", "", "event source: manual|generic|helm|kubectl|terraform (default manual)")
	f.Int64Var(&durationMS, "duration-ms", 0, "how long the change took, in milliseconds")
	f.StringSliceVar(&req.Artifacts, "artifacts", nil, "produced artifacts, e.g. registry/app:tag (repeatable)")
	_ = cmd.MarkFlagRequired("kind")
	_ = cmd.MarkFlagRequired("title")

	return cmd
}
