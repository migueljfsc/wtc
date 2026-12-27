package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/config"
	"github.com/migueljfsc/wtc/internal/dsn"
	"github.com/migueljfsc/wtc/internal/store"
)

// newMigrateCmd is the one-shot migration of a sqlite ledger to a server. It is
// the deliberate exception to "the CLI never opens the DB file": an offline
// admin operation run with serve stopped, like serve itself.
func newMigrateCmd() *cobra.Command {
	var configPath, from, to string

	cmd := &cobra.Command{
		Use:   "migrate",
		Args:  noArgs,
		Short: "Copy a sqlite ledger into postgres, mysql or mariadb (offline, idempotent)",
		Long: "Copies events, poller watermarks, and config overrides from the sqlite\n" +
			"ledger into a database on a server, creating the tables if needed. Run with\n" +
			"`wtc serve` STOPPED so the copy is the final consistent snapshot. Safe to\n" +
			"re-run: existing rows are skipped.",
		Example: "  wtc migrate --to 'postgres://wtc:secret@db:5432/wtc'\n" +
			"  wtc migrate --from /data/wtc.db --to 'mysql://wtc:secret@db:3306/wtc'",
		RunE: func(cmd *cobra.Command, _ []string) error {
			explicit := cmd.Flags().Changed("config")
			cfg, err := config.Load(configPath, !explicit)
			if err != nil {
				return err
			}
			if from == "" {
				from = cfg.Server.DB
			}
			if to == "" {
				to = cfg.Storage.DSN
			}
			if to == "" {
				return fmt.Errorf("no database to copy to: set --to or storage.dsn in %s", configPath)
			}

			res, err := store.MigrateLedger(cmd.Context(), from, to)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(),
				"migrated %s → %s:\n  events copied:  %d\n  events skipped: %d (already present)\n  watermarks:     %d\n  overrides:      %d\n",
				from, dsn.Backend(to), res.Events, res.EventsSkipped, res.Watermarks, res.Overrides)
			_, _ = fmt.Fprintf(cmd.OutOrStdout(),
				"next: set storage.backend=%s (and storage.dsn) in wtc.yaml, then start serve\n", dsn.Backend(to))
			return nil
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "wtc.yaml", "path to wtc.yaml (supplies defaults for --from/--to)")
	cmd.Flags().StringVar(&from, "from", "", "sqlite ledger path (default server.db from config)")
	cmd.Flags().StringVar(&to, "to", "", "address of the database (default storage.dsn from config)")
	return cmd
}
