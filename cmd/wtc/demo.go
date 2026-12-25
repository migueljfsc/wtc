package main

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/demo"
	"github.com/migueljfsc/wtc/internal/model"
)

// newDemoCmd seeds a synthetic week of change events so log/where/diff and the
// UI can be tried without wiring any real source. Events post through the API
// (the CLI never opens the DB) via /ingest/generic, so the daemon must be up.
func newDemoCmd(flags *clientFlags) *cobra.Command {
	var days int

	cmd := &cobra.Command{
		Use:   "demo",
		Args:  noArgs,
		Short: "Seed a synthetic week of change events (posts to /ingest/generic)",
		Long: `Seed a self-contained synthetic history — builds, deploys promoted
dev → staging → prod with realistic lag, a few build failures, ephemeral
pr-* envs, a manual change and an alert — so you can explore log, where,
diff, around and the UI without wiring GitHub or Flux.

Each run posts a fresh now-anchored window (unique dedup keys), so calling
it repeatedly stacks more history rather than updating in place.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if days < 1 {
				return fmt.Errorf("--days must be >= 1")
			}
			c := flags.resolve()
			reqs, exampleSHA := demo.Events(time.Now().UTC(), days, model.NewID())

			var deduped int
			for _, r := range reqs {
				resp, err := c.IngestGeneric(cmd.Context(), r)
				if err != nil {
					return fmt.Errorf("seed %q: %w", r.DedupKey, err)
				}
				if resp.Deduped {
					deduped++
				}
			}

			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "seeded %d events over %d days", len(reqs), days)
			if deduped > 0 {
				_, _ = fmt.Fprintf(out, " (%d updated existing)", deduped)
			}
			_, _ = fmt.Fprintf(out, "\n\nTry:\n")
			_, _ = fmt.Fprintf(out, "  wtc log --since %dh\n", days*24)
			_, _ = fmt.Fprintf(out, "  wtc diff staging prod\n")
			_, _ = fmt.Fprintf(out, "  wtc where %s\n", exampleSHA[:7])
			return nil
		},
	}
	cmd.Flags().IntVar(&days, "days", 7, "span of synthetic history in days")
	return cmd
}
