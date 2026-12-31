package main

import (
	"cmp"
	"fmt"
	"net/url"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/model"
)

func newLogCmd(flags *clientFlags) *cobra.Command {
	var (
		filter              filters
		since, until, query string
		limit               int
		asJSON              bool
	)

	cmd := &cobra.Command{
		Use:   "log",
		Short: "Show the change timeline, newest first",
		Long: `Lists what changed, newest first.

A merge that was deployed is one line with its deploys, which then name who opened the
pull request. One that has a line of its own hasn't been deployed, or not everywhere yet.
--json lists every event.`,
		Example: `  wtc log --env prod --since 2h
  wtc log --service api --since 7d --json
  wtc log --actor alice --source github --since yesterday`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			params, err := periodParams(since, until)
			if err != nil {
				return err
			}
			if err := filter.apply(params); err != nil {
				return err
			}
			if query != "" {
				params.Set("q", query)
			}
			params.Set("limit", strconv.Itoa(limit))

			resp, err := flags.resolve().Events(cmd.Context(), params)
			if err != nil {
				return err
			}

			if asJSON {
				// Full response object: scripted consumers need next_cursor
				// to detect truncation and paginate.
				return jsonOut(cmd, resp)
			}

			if len(resp.Events) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "no events")
				if !explainNothing(cmd, flags, filter.values()) && !cmd.Flags().Changed("since") {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "This covers the last %s; look further back with --since 7d.\n", since)
				}
				return nil
			}
			// Write errors surface at Flush; per-row errors are redundant.
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 2, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "TIME\tENV\tKIND\tSTATUS\tSERVICE\tVERSION\tTITLE\tACTOR")
			for _, ev := range model.JoinMerges(resp.Events) {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
					localTime(ev.TS),
					cmp.Or(model.Names(ev.Envs()), "-"), ev.Kind, ev.Status,
					cmp.Or(model.Names(ev.Services()), "-"), versionOf(ev), ev.Headline(), cmp.Or(ev.Actor, "-"),
				)
			}
			if err := w.Flush(); err != nil {
				return err
			}
			if resp.NextCursor != "" {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "… more events; raise --limit or narrow the window")
			}
			return nil
		},
	}

	filter = addFilters(cmd, "env", "cluster", "service", "repo", "owner", "kind", "status", "source", "actor")
	f := cmd.Flags()
	f.StringVarP(&query, "query", "q", "", "full-text search over title/service/actor/artifact")
	f.StringVar(&since, "since", "24h", "how far back: 2h, 7d, yesterday, 2026-07-01")
	f.StringVar(&until, "until", "", "end of the window, like --since (default now)")
	f.IntVar(&limit, "limit", 100, "max events")
	f.BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

// versionOf is the version that a deploy brought, in a column.
func versionOf(ev model.Event) string {
	if ev.Deployed == nil {
		return "-"
	}
	return ev.Deployed.Version
}

// localTime renders an instant for the terminal.
func localTime(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// periodParams turns --since and --until into query parameters. An empty until
// means now.
func periodParams(since, until string) (url.Values, error) {
	now := time.Now()
	from, err := parseWhen(since, now)
	if err != nil {
		return nil, fmt.Errorf("--since: %w", err)
	}
	params := url.Values{"since": {model.FormatTS(from)}}
	if until == "" {
		return params, nil
	}
	to, err := parseWhen(until, now)
	if err != nil {
		return nil, fmt.Errorf("--until: %w", err)
	}
	if to.Before(from) {
		return nil, fmt.Errorf("empty window: --until (%s) is before --since (%s)", localTime(to), localTime(from))
	}
	params.Set("until", model.FormatTS(to))
	return params, nil
}
