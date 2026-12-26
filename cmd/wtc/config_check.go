package main

import (
	"cmp"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/config"
	"github.com/migueljfsc/wtc/internal/store"
)

func newConfigCheckCmd(flags *clientFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "check <file>",
		Short: "Show what the rules in a file would change about the stored events",
		Long: `Try the rules of a config file, or of a values file of the Helm chart, on the
events that the server has stored. Nothing is saved.

Rules go for stored events as well as for new ones, so this is what happens once
the server starts with that file. It takes a token that may change rules.`,
		Example: `  wtc config check wtc.yaml`,
		Args:    needArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rules, err := config.ReadRules(args[0])
			if err != nil {
				return err
			}
			api := flags.resolve()
			run, err := api.PreviewRules(cmd.Context(), rules)
			if err != nil {
				return err
			}
			if asJSON {
				return jsonOut(cmd, run)
			}
			printRelabelling(cmd.OutOrStdout(), run)
			if now, err := api.Config(cmd.Context()); err == nil && now.RulesOverridden {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "\nThe server uses rules that were saved in the portal instead of those in its config file.\nThe file counts once they are reset there (Configuration, Edit, Reset to file).")
			}
			return nil
		},
	}
	cmd.ValidArgsFunction = files
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func printRelabelling(out io.Writer, run store.Relabelling) {
	const which = "stored events that rules can say something about"
	if run.Changed == 0 {
		_, _ = fmt.Fprintf(out, "These rules would change none of the %d %s.\n", run.Checked, which)
		return
	}
	_, _ = fmt.Fprintf(out, "These rules would change %d of the %d %s:\n\n", run.Changed, run.Checked, which)
	w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "EVENTS\tFIELD\tNOW\tTHEN\tFOR EXAMPLE")
	for _, c := range run.Changes {
		if c.Field == "images" {
			c.Field, c.To = "image versions", "read differently"
		}
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", c.Events, c.Field, cmp.Or(c.From, "-"), cmp.Or(c.To, "-"), c.Example.Title)
	}
	_ = w.Flush()
}
