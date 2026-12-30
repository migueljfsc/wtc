package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/notify"
	"github.com/migueljfsc/wtc/internal/query"
)

func jsonOut(cmd *cobra.Command, v any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func newWhereCmd(flags *clientFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "where <sha|tag>",
		Short: "Trace a change: build → intent (merge/push) → applied per env",
		Args:  needArgs(1),
		Example: `  wtc where 4f2a91c
  wtc where ghcr.io/org/app:sha-4f2a91c --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := flags.resolve().Where(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if asJSON {
				return jsonOut(cmd, r)
			}
			out := cmd.OutOrStdout()

			if len(r.Builds)+len(r.Intents)+len(r.Envs) == 0 {
				for _, n := range r.Notes {
					_, _ = fmt.Fprintln(out, n)
				}
				return nil
			}
			_, _ = fmt.Fprintf(out, "%s\n", r.Sha)
			for _, b := range r.Builds {
				_, _ = fmt.Fprintf(out, "  BUILD    %s  %s  %s  %s\n",
					localTime(b.TS), b.Status, cmp.Or(b.Service, "-"), b.Title)
			}
			if len(r.Builds) == 0 {
				_, _ = fmt.Fprintln(out, "  BUILD    (none recorded)")
			}
			if len(r.Envs) == 0 {
				for _, in := range r.Intents {
					_, _ = fmt.Fprintf(out, "  %-7s  %s  %s\n", strings.ToUpper(string(in.Kind)), localTime(in.TS), in.Title)
				}
			}
			for _, e := range r.Envs {
				_, _ = fmt.Fprintf(out, "  ENV %s\n", cmp.Or(e.Env, "(unmapped)"))
				if e.Intent != nil {
					_, _ = fmt.Fprintf(out, "    intent   %s  %s  %s\n",
						localTime(e.Intent.TS), e.Intent.Kind, e.Intent.Title)
				}
				if e.Applied != nil {
					lag := ""
					if e.LagMS != nil {
						lag = fmt.Sprintf("  (lag %s)", (time.Duration(*e.LagMS) * time.Millisecond).Round(time.Second))
					}
					_, _ = fmt.Fprintf(out, "    applied  %s  %s  %s  %s%s\n",
						localTime(e.Applied.TS), e.Applied.Status, versionOf(*e.Applied), e.Applied.Title, lag)
				}
				if e.Again != nil {
					_, _ = fmt.Fprintf(out, "    again    %s  %s  %s\n", localTime(e.Again.TS), versionOf(*e.Again), e.Again.Title)
				}
				if e.Removed != nil {
					_, _ = fmt.Fprintf(out, "    removed  %s\n", localTime(e.Removed.TS))
				}
				if e.RolledBack != nil {
					_, _ = fmt.Fprintf(out, "    undone   %s  %s  %s\n", localTime(e.RolledBack.TS), versionOf(*e.RolledBack), e.RolledBack.Headline())
				}
				if e.Replaced != nil {
					_, _ = fmt.Fprintf(out, "    now      %s  %s  %s\n", localTime(e.Replaced.TS), versionOf(*e.Replaced), e.Replaced.Headline())
				}
				for _, u := range e.Unknown {
					_, _ = fmt.Fprintf(out, "    unknown  %s\n", u)
				}
			}
			for _, n := range r.Notes {
				_, _ = fmt.Fprintf(out, "  note: %s\n", n)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newChangesCmd(flags *clientFlags) *cobra.Command {
	var asJSON bool
	var since, until string
	var filter filters
	cmd := &cobra.Command{
		Use:   "changes",
		Args:  noArgs,
		Short: "List logical changes (build → merge → per-env deploys, grouped by sha)",
		Long: `Collapses every event carrying one app commit sha — its build, merge/push,
and per-env deploys — into a single change, newest first. A change spans all
the envs it reached even though each env's deploy is a distinct manifests
revision. Use "wtc where <sha>" to expand one change's full journey.`,
		Example: "  wtc changes --since 7d\n  wtc changes --service api --env prod\n  wtc changes --since 24h --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			params, err := periodParams(since, until)
			if err != nil {
				return err
			}
			if err := filter.apply(params); err != nil {
				return err
			}

			r, err := flags.resolve().Changesets(cmd.Context(), params)
			if err != nil {
				return err
			}
			if asJSON {
				return jsonOut(cmd, r)
			}
			out := cmd.OutOrStdout()
			if len(r.Changesets) == 0 {
				_, _ = fmt.Fprintln(out, "no changes with a resolvable sha in the window")
				explainNothing(cmd, flags, filter.values())
				return nil
			}
			w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "CHANGE\tSERVICES\tENVS\tSTATUS\tLATEST\tTITLE")
			for _, cs := range r.Changesets {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
					short7(cs.Sha), shortList(cs.Services),
					cmp.Or(strings.Join(cs.Envs, ","), "-"), standing(cs),
					localTime(cs.LastTS), firstLine(cs.Title))
			}
			return w.Flush()
		},
	}
	filter = addFilters(cmd, "env", "cluster", "service", "owner")
	cmd.Flags().StringVar(&since, "since", "7d", "window start: 2h, 7d, yesterday, 2026-07-01")
	cmd.Flags().StringVar(&until, "until", "", "window end, like --since (default now)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func short7(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func newDoraCmd(flags *clientFlags) *cobra.Command {
	var asJSON bool
	var since, until, window string
	cmd := &cobra.Command{
		Use:   "dora",
		Args:  noArgs,
		Short: "Deploy-quality metrics: change-failure rate and MTTR, by env and team",
		Long: `Change-failure rate (deploys that failed, or that were rolled back or the likeliest
cause of an alert within --window) and MTTR (mean alert firing→resolved),
overall and grouped by env and owning team, plus lead time (build/merge →
deploy) per env. What Flux or Argo CD applies only counts as a deploy when it
brings a version that wasn't there.`,
		Example: "  wtc dora --since 30d\n  wtc dora --since 90d --window 2h --json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			params, err := periodParams(since, until)
			if err != nil {
				return err
			}
			if window != "" {
				params.Set("window", window)
			}

			r, err := flags.resolve().DORA(cmd.Context(), params)
			if err != nil {
				return err
			}
			if asJSON {
				return jsonOut(cmd, r)
			}

			out := cmd.OutOrStdout()
			win := model.Span(time.Duration(r.WindowSeconds) * time.Second)
			_, _ = fmt.Fprintf(out, "%s → %s   (failure window %s)\n\n",
				r.Since.Local().Format("2006-01-02"), r.Until.Local().Format("2006-01-02"), win)
			_, _ = fmt.Fprintf(out, "overall: %d deploys · %s change-failure rate · %s MTTR (%d incidents)\n",
				r.Overall.Deploys, doraPct(r.Overall.ChangeFailureRate), doraDur(r.Overall.MTTRSeconds), r.Overall.Incidents)
			if n := r.Overall.Unchanged; n > 0 {
				_, _ = fmt.Fprintf(out, "not counted: %d reports from Flux or Argo CD without a new version\n", n)
			}

			table := func(header string, groups []query.DORAGroup) {
				if len(groups) == 0 {
					return
				}
				_, _ = fmt.Fprintf(out, "\n%s\n", header)
				w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
				_, _ = fmt.Fprintln(w, "\tDEPLOYS\tCFR\tMTTR\tINCIDENTS")
				for _, g := range groups {
					_, _ = fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%d\n",
						g.Key, g.Deploys, doraPct(g.ChangeFailureRate), doraDur(g.MTTRSeconds), g.Incidents)
				}
				_ = w.Flush()
			}
			table("BY ENV", r.ByEnv)
			table("BY TEAM", r.ByOwner)

			if len(r.LeadTime) > 0 {
				_, _ = fmt.Fprintf(out, "\nLEAD TIME (build/merge → deploy)\n")
				w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
				_, _ = fmt.Fprintln(w, "\tSAMPLES\tMEDIAN\tP90")
				for _, g := range r.LeadTime {
					_, _ = fmt.Fprintf(w, "%s\t%d\t%s\t%s\n",
						g.Env, g.Samples, doraDur(g.MedianSeconds), doraDur(g.P90Seconds))
				}
				_ = w.Flush()
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&since, "since", "30d", "window start: 2h, 30d, yesterday, 2026-07-01")
	cmd.Flags().StringVar(&until, "until", "", "window end, like --since (default now)")
	cmd.Flags().StringVar(&window, "window", "", "deploy→failure attribution span, e.g. 60m (default 1h)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func doraPct(f float64) string { return fmt.Sprintf("%.1f%%", f*100) }

// doraDur formats a *seconds duration (MTTR, lead time); "-" when absent.
func doraDur(secs *float64) string {
	if secs == nil {
		return "-"
	}
	return model.Span(time.Duration(*secs) * time.Second)
}

func newDiffCmd(flags *clientFlags) *cobra.Command {
	var asJSON bool
	var atStr string
	cmd := &cobra.Command{
		Use:   "diff <envA> <envB>",
		Short: "Compare what is running in two environments",
		Args:  needArgs(2),
		Example: "  wtc diff staging prod\n" +
			"  wtc diff staging prod --at 24h        # what differed a day ago\n" +
			"  wtc diff staging prod --at 2026-07-01T00:00:00Z",
		RunE: func(cmd *cobra.Command, args []string) error {
			var at time.Time
			if atStr != "" {
				var err error
				if at, err = parseWhen(atStr, time.Now()); err != nil {
					return fmt.Errorf("--at: %w", err)
				}
			}
			r, err := flags.resolve().Diff(cmd.Context(), args[0], args[1], at)
			if err != nil {
				return err
			}
			if asJSON {
				return jsonOut(cmd, r)
			}
			out := cmd.OutOrStdout()
			if !at.IsZero() {
				_, _ = fmt.Fprintf(out, "as of %s\n", at.Local().Format(time.RFC3339))
			}
			if err := printDiff(out, &r); err != nil {
				return err
			}
			if len(r.Rows) == 0 {
				_, _ = fmt.Fprintf(out, "no services with successful deploys in %s or %s\n", r.EnvA, r.EnvB)
			}
			if !slices.ContainsFunc(r.Rows, func(row query.DiffRow) bool { return row.OnlyIn == "" }) {
				explainNothing(cmd, flags, map[string]string{"env": args[0] + "," + args[1]})
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	cmd.Flags().StringVar(&atStr, "at", "", "as of a past moment: 2h, 7d, yesterday, 2026-07-01")
	return cmd
}

func printDiff(out io.Writer, r *query.DiffReport) error {
	w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
	_, _ = fmt.Fprintf(w, "SERVICE\t%s\t%s\tSTATE\tDRIFT\tLAST ACTOR\n", r.EnvA, r.EnvB)
	unsure := false
	for _, row := range r.Rows {
		state := "in sync"
		switch {
		case row.OnlyIn != "":
			state = "only in " + row.OnlyIn
		case row.AClusters != nil && row.BClusters != nil:
			state = "DIFFERS in both"
		case row.AClusters != nil:
			state = "DIFFERS in " + r.EnvA
		case row.BClusters != nil:
			state = "DIFFERS in " + r.EnvB
		case row.Unsure() && row.Basis == query.BasisChart:
			state = "same chart"
		case row.Unsure():
			state = "same commit"
		case !row.InSync:
			state = "DRIFT"
		}
		drift := "-"
		if row.DriftSeconds != nil {
			drift = model.Span(time.Duration(*row.DriftSeconds) * time.Second)
		}
		mark := ""
		if row.Basis == query.BasisManifests || row.Basis == query.BasisChart {
			mark = "*"
			unsure = true
		}
		a, b := row.Versions()
		_, _ = fmt.Fprintf(w, "%s%s\t%s\t%s\t%s\t%s\t%s\n",
			row.Service, mark, cmp.Or(a, "-"), cmp.Or(b, "-"), state, drift, cmp.Or(row.LastActor, "-"))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, row := range r.Rows {
		for i, clusters := range [][]query.ClusterVersion{row.AClusters, row.BClusters} {
			var run []string
			for _, c := range clusters {
				run = append(run, fmt.Sprintf("%s on %s", c.Version, c.Cluster))
			}
			if len(run) > 0 {
				_, _ = fmt.Fprintf(out, "%s in %s: %s\n", row.Service, []string{r.EnvA, r.EnvB}[i], strings.Join(run, ", "))
			}
		}
	}
	if unsure {
		_, _ = fmt.Fprintln(out, "* compared by the commit of the manifests or the chart's version, since the images aren't known")
	}
	return nil
}

var ulidLike = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

func newAroundCmd(flags *clientFlags) *cobra.Command {
	var window time.Duration
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "around <ts|event-id>",
		Short: "What changed in the window before an instant (or an alert event)",
		Args:  needArgs(1),
		Example: `  wtc around 2026-07-14T13:41:34Z --window 30m
  wtc around 01KXGA0ZP6QQ9M129XYAR1KTSY     # an alert's event id`,
		RunE: func(cmd *cobra.Command, args []string) error {
			params, err := anchorParams(args[0], window)
			if err != nil {
				return err
			}
			resp, err := flags.resolve().Around(cmd.Context(), params)
			if err != nil {
				return err
			}
			if asJSON {
				return jsonOut(cmd, resp)
			}
			if len(resp.Events) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "no changes in the window")
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 2, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "TIME\tENV\tKIND\tSTATUS\tSERVICE\tVERSION\tTITLE")
			for _, ev := range resp.Events {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
					ev.TS.Local().Format("15:04:05"),
					cmp.Or(model.Names(ev.Envs()), "-"), ev.Kind, ev.Status, cmp.Or(model.Names(ev.Services()), "-"), versionOf(ev), ev.Headline())
			}
			return w.Flush()
		},
	}
	cmd.Flags().DurationVar(&window, "window", 30*time.Minute, "how far back to look")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newBlastCmd(flags *clientFlags) *cobra.Command {
	var window time.Duration
	var env, service string
	var limit int
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "blast <ts|event-id>",
		Short: "Rank the changes most likely to have caused an alert",
		Long: `Rank the changes most likely to have caused an alert ("blast radius").

Anchor on an alert's event id (or a bare instant) to score the changes in the
preceding window as suspects; for a resolved alert that is the window before it
began. Anchor on a deploy (any non-alert change) and
the direction flips: it lists the alerts that fired after it — "did my change
cause noise?".

Scoring is a fixed, documented heuristic — deterministic, never ML:
  recency        0–30  linear within the window (closer to the anchor = higher)
  same env       +30   the hard signal (disabled when the anchor has no env)
  same service   +20   booster only — alerts often lack a clean service
  kind           +15   deploy / rollback / removal / config_change / schema_change
                 +12   infra_change   +10 manual   +5 merge/push   +2 build
  failed state   +10   a failed/degraded change right before the alert

When the first suspect is a deploy, the last line is the newest earlier version
that ran there without an alert on the service: a candidate to go back to.`,
		Args: needArgs(1),
		Example: `  wtc blast 01KXGA0ZP6QQ9M129XYAR1KTSY          # an alert's event id
  wtc blast 2026-07-18T12:00:00Z --env prod   # a bare instant needs --env
  wtc blast <deploy-event-id> --window 1h     # alerts after my deploy`,
		RunE: func(cmd *cobra.Command, args []string) error {
			params, err := anchorParams(args[0], window)
			if err != nil {
				return err
			}
			if env != "" {
				params.Set("env", env)
			}
			if service != "" {
				params.Set("service", service)
			}
			if limit > 0 {
				params.Set("limit", fmt.Sprint(limit))
			}
			r, err := flags.resolve().Blast(cmd.Context(), params)
			if err != nil {
				return err
			}
			if asJSON {
				return jsonOut(cmd, r)
			}
			out := cmd.OutOrStdout()

			what := "Likely causes"
			if r.Direction == "effects" {
				what = "Alerts after"
			}
			anchor := r.AnchorTS.Local().Format("2006-01-02 15:04:05")
			if r.Anchor != nil {
				what := r.Anchor.Headline()
				if r.Anchor.Deployed != nil {
					what = versionOf(*r.Anchor) + ", " + what
				}
				anchor = fmt.Sprintf("%s (%s)", what, anchor)
			}
			_, _ = fmt.Fprintf(out, "%s %s — window %s\n", what, anchor, time.Duration(r.WindowMS)*time.Millisecond)

			if len(r.Suspects) > 0 {
				w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
				_, _ = fmt.Fprintln(w, "SCORE\tTIME\tENV\tKIND\tSTATUS\tSERVICE\tVERSION\tTITLE\tWHY")
				for _, sp := range r.Suspects {
					e := sp.Event
					_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
						sp.Score, e.TS.Local().Format("15:04:05"),
						cmp.Or(model.Names(e.Envs()), "-"), e.Kind, e.Status, cmp.Or(model.Names(e.Services()), "-"),
						versionOf(e), e.Headline(), strings.Join(sp.Reasons, " · "))
				}
				if err := w.Flush(); err != nil {
					return err
				}
			}
			if q := r.LastQuiet; q != nil {
				_, _ = fmt.Fprintf(out, "Last version without alerts: %s, deployed %s, ran %s\n",
					q.Version, localTime(q.Event.TS), model.Span(time.Duration(q.RanMS)*time.Millisecond))
			}
			for _, n := range r.Notes {
				_, _ = fmt.Fprintf(out, "  note: %s\n", n)
			}
			return nil
		},
	}
	cmd.Flags().DurationVar(&window, "window", 2*time.Hour, "how far to look (back for causes, forward for effects)")
	cmd.Flags().StringVar(&env, "env", "", "env scoring context (overrides the anchor event's)")
	cmd.Flags().StringVar(&service, "service", "", "service scoring context (overrides the anchor event's)")
	cmd.Flags().IntVar(&limit, "limit", 0, "maximum suspects (default 20, capped at 100)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newHandoffCmd(flags *clientFlags) *cobra.Command {
	var since, slackWebhook string
	var asJSON, asMarkdown bool
	var filter filters
	cmd := &cobra.Command{
		Use:   "handoff",
		Args:  noArgs,
		Short: "What whoever takes over should know: what fires or is broken, what was deployed and by whom",
		Example: `  wtc handoff --since 8h
  wtc handoff --since yesterday --env prod --owner shop
  wtc handoff --since 7d --markdown > handoff.md`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			params := url.Values{}
			if err := cmp.Or(setWhen(params, "since", since), filter.apply(params)); err != nil {
				return err
			}
			r, err := flags.resolve().Handoff(cmd.Context(), params)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			switch {
			case slackWebhook != "":
				if err := notify.Slack(cmd.Context(), slackWebhook, r.SlackText(true)); err != nil {
					return err
				}
				_, _ = fmt.Fprintln(out, "posted to Slack")
				return nil
			case asJSON:
				return jsonOut(cmd, r)
			case asMarkdown:
				_, _ = fmt.Fprint(out, r.Markdown())
			default:
				_, _ = fmt.Fprint(out, r.Text())
			}
			if len(r.Alerts)+len(r.Failures)+len(r.Overdue)+len(r.Envs)+len(r.Others) == 0 {
				explainNothing(cmd, flags, filter.values())
			}
			return nil
		},
	}
	filter = addFilters(cmd, "env", "cluster", "service", "owner")
	cmd.Flags().StringVar(&since, "since", "7d", "window start: 2h, 7d, yesterday, 2026-07-01")
	cmd.Flags().StringVar(&slackWebhook, "slack-webhook", "", "post it to this Slack incoming-webhook URL instead of printing it")
	cmd.Flags().BoolVar(&asMarkdown, "markdown", false, "output Markdown")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	cmd.MarkFlagsMutuallyExclusive("slack-webhook", "markdown", "json")
	return cmd
}

// standing says where a change is now. An earlier try that failed doesn't count
// once a later one worked.
func standing(c query.Changeset) string {
	var failed, undone []string
	for _, s := range c.Stages {
		switch {
		case s.Status.Broken():
			failed = append(failed, s.Env)
		case s.RolledBack != nil:
			undone = append(undone, s.Env)
		}
	}
	switch {
	case len(failed) > 0:
		return "failed in " + shortList(failed)
	case len(undone) > 0:
		return "rolled back in " + shortList(undone)
	case c.Deployed:
		return "deployed"
	case c.Build != nil && c.Build.Status.Broken():
		return "build failed"
	default:
		return "in progress"
	}
}
