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
	var service, owner string
	var asJSON, exitCode bool
	cmd := &cobra.Command{
		Use:   "overdue",
		Short: "What should have happened by now and didn't",
		Long: `Lists promotions that were merged and never deployed, runs that never finished,
versions that wait longer than usual for the next environment, and sources that
have gone quiet.

"Usual" is how long the same thing took in the last 30 days. wtc can only say what
it has heard: a lost webhook looks like a deploy that never came.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			params := url.Values{}
			if service != "" {
				params.Set("service", service)
			}
			if owner != "" {
				params.Set("owner", owner)
			}
			r, err := flags.resolve().Overdue(cmd.Context(), params)
			if err != nil {
				return err
			}
			if asJSON {
				err = jsonOut(cmd, r)
			} else {
				err = printOverdue(cmd.OutOrStdout(), &r)
			}
			if err == nil && exitCode && len(r.Items) > 0 {
				return errors.New(r.Headline())
			}
			return err
		},
	}
	cmd.Flags().StringVar(&service, "service", "", "only these services (comma-separated)")
	cmd.Flags().StringVar(&owner, "owner", "", "only services of these teams (comma-separated)")
	cmd.Flags().BoolVar(&exitCode, "exit-code", false, "fail when anything is overdue")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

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
	}
	return w.Flush()
}
