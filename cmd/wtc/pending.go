package main

import (
	"cmp"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/query"
)

func newPendingCmd(flags *clientFlags) *cobra.Command {
	var at string
	var filter filters
	var asJSON, asMarkdown bool
	cmd := &cobra.Command{
		Use:   "pending [<from> <to>]",
		Short: "What promoting one environment to another would ship",
		Long: `Lists, per service, the pull requests merged between the version running in <to>
and the one running in <from>, who made them, and how the newer version has done
so far. Those that bring database migrations are marked. It changes nothing.
Without environments, it is about the last step to production, such as staging to prod.

Pull requests that only bump an image tag are left out. Changes are found by merge
time, so a version built from another branch can mislead the list; the compare link
is there to check.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return nil
			}
			return needArgs(2)(cmd, args)
		},
		Example: `  wtc pending
  wtc pending dev staging
  wtc pending staging prod --service api
  wtc pending staging prod --markdown | pbcopy   # for the promotion PR`,
		RunE: func(cmd *cobra.Command, args []string) error {
			params := url.Values{}
			if len(args) == 2 {
				params = url.Values{"from": {args[0]}, "to": {args[1]}}
			}
			if err := setWhen(params, "at", at); err != nil {
				return err
			}
			if err := filter.apply(params); err != nil {
				return err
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
				if err := printPending(out, &r.PendingReport); err != nil {
					return err
				}
				inBoth := len(r.Same) > 0 || len(r.SameManifests)+len(r.SameChart) > 0 || slices.ContainsFunc(r.Services, func(s query.PendingService) bool { return s.Current != "" })
				if !inBoth {
					explainNothing(cmd, flags, map[string]string{"env": r.From + "," + r.To}, filter.values())
				}
				return nil
			}
		},
	}
	filter = addFilters(cmd, "service", "owner")
	cmd.Flags().StringVar(&at, "at", "", "as of a past moment: 2h, 7d, yesterday, 2026-07-01")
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
			if aside := c.Aside(s.Service); aside != "" {
				title += " (" + aside + ")"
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
	if len(r.SameManifests) > 0 {
		_, _ = fmt.Fprintf(out, "\n%s: %s\n", query.SameManifestsText, strings.Join(r.SameManifests, ", "))
	}
	if len(r.SameChart) > 0 {
		_, _ = fmt.Fprintf(out, "\n%s: %s\n", query.SameChartText, strings.Join(r.SameChart, ", "))
	}
	if len(r.OnlyInTo) > 0 {
		_, _ = fmt.Fprintf(out, "\nNot in %s: %s\n", r.From, strings.Join(r.OnlyInTo, ", "))
	}
	if unchecked := r.Unchecked(); unchecked != "" {
		_, _ = fmt.Fprintf(out, "\n%s.\n", unchecked)
	}
	return nil
}
