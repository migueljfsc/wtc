package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/query"
)

func newOverdueCmd(flags *clientFlags) *cobra.Command {
	var filter filters
	var asJSON, exitCode bool
	cmd := &cobra.Command{
		Use:   "overdue",
		Short: "What should have happened by now and didn't",
		Long: `Lists promotions that were merged and never deployed, runs that never finished,
what Flux can't fetch, image tags that it can't update, what waits for a dependency,
Kustomizations that stopped reconciling, versions that wait longer than usual for the
next environment, and sources that have gone quiet.

"Usual" is how long the same thing took in the last 30 days. wtc can only say what
it has heard: a lost webhook looks like a deploy that never came.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			params := url.Values{}
			if err := filter.apply(params); err != nil {
				return err
			}
			r, err := flags.resolve().Overdue(cmd.Context(), params)
			if err != nil {
				return err
			}
			if asJSON {
				err = jsonOut(cmd, r)
			} else {
				err = printOverdue(cmd.OutOrStdout(), &r)
				if len(r.Items) == 0 {
					explainNothing(cmd, flags, filter.values())
				}
			}
			if err == nil && exitCode && len(r.Items) > 0 {
				return errors.New(r.Headline())
			}
			return err
		},
	}
	filter = addFilters(cmd, "service", "owner")
	cmd.Flags().BoolVar(&exitCode, "exit-code", false, "fail when anything is overdue")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

// overdueMaxReason is how much of an error message fits next to the rest.
const overdueMaxReason = 200

func printOverdue(out io.Writer, r *query.OverdueReport) error {
	if len(r.Items) == 0 {
		_, err := fmt.Fprintln(out, r.Headline())
		return err
	}
	w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
	check := ""
	for _, i := range r.Items {
		if i.Check != check {
			check = i.Check
			_, _ = fmt.Fprintln(w, query.OverdueTitle(check))
		}
		_, _ = fmt.Fprintf(w, "  %s\t%s\t%s\n", i.Subject, i.What, i.Detail)
		if i.Note != "" {
			_, _ = fmt.Fprintf(w, "  \t\t%s\n", i.Note)
		}
		if reason := query.Plain.Reason(i.Reason, overdueMaxReason); reason != "" {
			_, _ = fmt.Fprintf(w, "  \t\t%s\n", reason)
		}
	}
	return w.Flush()
}
