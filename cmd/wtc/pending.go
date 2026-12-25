package main

import (
	"cmp"
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

func newPendingCmd(flags *clientFlags) *cobra.Command {
	var service, owner, at string
	var asJSON, asMarkdown bool
	cmd := &cobra.Command{
		Use:   "pending <from> <to>",
		Short: "What promoting one environment to another would ship",
		Long: `Lists, per service, the pull requests merged between the version running in <to>
and the one running in <from>, who made them, and how the newer version has done
so far. It changes nothing.

Pull requests that only bump an image tag are left out. Changes are found by merge
time, so a version built from another branch can mislead the list; the compare link
is there to check.`,
		Args: cobra.ExactArgs(2),
		Example: `  wtc pending staging prod
  wtc pending staging prod --service api
  wtc pending staging prod --markdown | pbcopy   # for the promotion PR`,
		RunE: func(cmd *cobra.Command, args []string) error {
			params := url.Values{"from": {args[0]}, "to": {args[1]}}
			if at != "" {
				ts, err := model.ParseTimeRef(at, time.Now())
				if err != nil {
					return fmt.Errorf("--at: %w", err)
				}
				params.Set("at", model.FormatTS(ts))
			}
			if service != "" {
				params.Set("service", service)
			}
			if owner != "" {
				params.Set("owner", owner)
			}
			r, err := flags.resolve().Pending(cmd.Context(), params)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			switch {
			case asJSON:
				return jsonOut(cmd, r)
			case asMarkdown:
				_, err = io.WriteString(out, r.Markdown)
				return err
			default:
				return printPending(out, &r.PendingReport)
			}
		},
	}
	cmd.Flags().StringVar(&service, "service", "", "only these services (comma-separated)")
	cmd.Flags().StringVar(&owner, "owner", "", "only services of these teams (comma-separated)")
	cmd.Flags().StringVar(&at, "at", "", "as of a past moment: 2h, 7d, or RFC3339")
	cmd.Flags().BoolVar(&asMarkdown, "markdown", false, "output Markdown for a pull request")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	cmd.MarkFlagsMutuallyExclusive("markdown", "json")
	return cmd
}

func printPending(out io.Writer, r *query.PendingReport) error {
	_, _ = fmt.Fprintln(out, r.Headline())
	for _, s := range r.Services {
		_, _ = fmt.Fprintf(out, "\n%s  %s → %s · %s\n", s.Service, cmp.Or(s.Current, "(nothing)"), s.Next, r.Age(s))
		w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
		for _, c := range s.Changes {
			title := c.Title
			if c.Unsure {
				title += " (may not affect " + s.Service + ")"
			}
			_, _ = fmt.Fprintf(w, "  %s\t%s\t%s\n", c.Number, title, cmp.Or(c.Actor, "-"))
		}
		if err := w.Flush(); err != nil {
			return err
		}
		for _, line := range r.Remarks(s) {
			_, _ = fmt.Fprintf(out, "  %s\n", line)
		}
		if s.CompareURL != "" {
			_, _ = fmt.Fprintf(out, "  %s\n", s.CompareURL)
		}
	}
	if len(r.Same) > 0 {
		_, _ = fmt.Fprintf(out, "\nThe same in both: %s\n", strings.Join(r.Same, ", "))
	}
	if len(r.OnlyInTo) > 0 {
		_, _ = fmt.Fprintf(out, "\nNot in %s: %s\n", r.From, strings.Join(r.OnlyInTo, ", "))
	}
	return nil
}
