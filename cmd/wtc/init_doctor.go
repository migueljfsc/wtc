package main

import (
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/ingest/flux"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// initTemplate is the scaffold written by `wtc init` — a minimal working
// config the operator fills in. Kept aligned with SPEC §2.
const initTemplate = `# wtc configuration — see docs/SPEC.md §2
server:
  listen: ":8484"
  db: ./wtc.db

auth:
  api_tokens:
    - ${WTC_API_TOKEN}          # export WTC_API_TOKEN before starting
  # read_tokens:                # can look but not change: dashboards, feeds, AI assistants
  #   - ${WTC_READ_TOKEN}

sources:
  github:
    api_token: ${WTC_GH_API_TOKEN}   # PAT with read on Actions/Contents/PRs
    poll_interval: 60s
    repos: []                        # owner/name entries to poll
    # webhook_secret: ${WTC_GH_WEBHOOK_SECRET}  # only with a public endpoint

# Ordered env/service inference rules — SPEC §3. Unmatched events land with
# env="" and show up in wtc doctor; wtc never guesses.
rules:
  - match: { source: github, event: workflow_run }
    set:   { service: "{{ trimPrefix .Repo \"YOUR-ORG/\" }}" }
`

const initChecklist = `
wrote %s

next steps:
  1. export WTC_API_TOKEN=<random secret>       # CLI/API auth
  2. export WTC_GH_API_TOKEN=<github PAT>       # poller auth (read-only:
     Actions, Contents, Pull requests, Metadata)
  3. edit %s: add repos, adjust rules to your org
  4. wtc serve --config %s
  5. wtc log --since 24h                        # events within one poll interval
  6. wtc doctor                                 # source health + unmapped events

docs: docs/setup/github-poller.md · docs/setup/github-webhook.md
`

func newInitCmd() *cobra.Command {
	var path string
	cmd := &cobra.Command{
		Use:   "init",
		Args:  noArgs,
		Short: "Scaffold a wtc.yaml and print the wiring checklist",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := os.Stat(path); err == nil {
				return fmt.Errorf("%s already exists — refusing to overwrite", path)
			}
			if err := os.WriteFile(path, []byte(initTemplate), 0o600); err != nil {
				return fmt.Errorf("write %s: %w", path, err)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), initChecklist, path, path, path)
			return nil
		},
	}
	cmd.Flags().StringVar(&path, "config", "wtc.yaml", "where to write the scaffold")
	cmd.AddCommand(newInitFluxCmd())
	return cmd
}

func newDoctorCmd(flags *clientFlags) *cobra.Command {
	var (
		asJSON     bool
		maxSilence time.Duration
	)
	cmd := &cobra.Command{
		Use:   "doctor",
		Args:  noArgs,
		Short: "Report ingest source health, unmapped events, and poller state",
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := flags.resolve().Doctor(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return jsonOut(cmd, r)
			}

			now := time.Now()
			printDoctor(cmd.OutOrStdout(), &r, now)
			var silent []string
			for _, h := range r.Sources {
				if maxSilence > 0 && now.Sub(h.LastTS) > maxSilence {
					silent = append(silent, h.Source)
				}
			}
			if len(silent) > 0 {
				return fmt.Errorf("source(s) silent longer than %s: %v", maxSilence, silent)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	cmd.Flags().DurationVar(&maxSilence, "max-silence", 0, "exit non-zero if any source's last event is older than this (0 = disabled)")
	return cmd
}

// printDoctor writes the report for people.
func printDoctor(out io.Writer, r *store.DoctorReport, now time.Time) {
	_, _ = fmt.Fprintf(out, "events: %d total · db %s", r.TotalEvents, humanBytes(r.DBSizeBytes))
	if r.OldestEvent != nil {
		_, _ = fmt.Fprintf(out, " · oldest %s ago", model.Span(now.Sub(*r.OldestEvent)))
	}
	_, _ = fmt.Fprint(out, "\n\n")

	w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "SOURCE\tLAST EVENT\t24H COUNT")
	for _, s := range r.Sources {
		_, _ = fmt.Fprintf(w, "%s\t%s ago\t%d\n", s.Source, model.Span(now.Sub(s.LastTS)), s.Count24h)
	}
	for _, name := range r.Waiting {
		_, _ = fmt.Fprintf(w, "%s\tnothing yet\t0\n", name)
	}
	for _, name := range r.WaitingClusters {
		_, _ = fmt.Fprintf(w, "cluster %s\tnothing yet\t0\n", name)
	}
	_ = w.Flush()

	if len(r.PollFailures) > 0 {
		_, _ = fmt.Fprintln(out, "\npolling fails:")
	}
	for _, p := range r.PollFailures {
		repos := p.Repos[0]
		if n := len(p.Repos) - 1; n > 0 {
			repos += fmt.Sprintf(" and %d more", n)
		}
		_, _ = fmt.Fprintf(out, "  %s: failing for %s (%s)\n    · %s\n", p.Source, model.Span(now.Sub(p.Since)), repos, p.LastError)
	}
	deliveries := func(heading string, list []store.SourceError) {
		if len(list) > 0 {
			_, _ = fmt.Fprintln(out, heading)
		}
		for _, e := range list {
			_, _ = fmt.Fprintf(out, "  %s: %d, the last %s ago\n    · %s\n", e.Source, e.Count, model.Span(now.Sub(e.LastAt)), e.LastError)
		}
	}
	deliveries("\ndeliveries refused — is the key or token the same on both sides?", r.Refused)
	deliveries("\ndeliveries stored, but with something missing:", r.Incomplete)

	if len(r.Unheard) > 0 {
		_, _ = fmt.Fprintln(out, "\nFlux changed these, but they never reported — add the lines to eventSources of the Alert:")
	}
	for _, u := range r.Unheard {
		where := "no cluster name"
		if u.Cluster != "" {
			where = "cluster " + u.Cluster
		}
		line := flux.Reporter{Kind: u.Kind, Namespace: u.Namespace}.EventSource()
		_, _ = fmt.Fprintf(out, "  %s: %s, changed %s ago\n    %s\n", where, model.Names(u.Objects), model.Span(now.Sub(u.Since)), line)
	}

	if len(r.Conflicts) > 0 {
		_, _ = fmt.Fprintln(out, "\nThe same service in several namespaces — tell them apart with a rule that matches the namespace.\nFor previews of pull requests see docs/setup/previews.md:")
	}
	for _, c := range r.Conflicts {
		_, _ = fmt.Fprintf(out, "  %s in %s: %s\n", c.Service, c.Env, model.Names(c.Objects))
	}

	if len(r.Aliases) > 0 {
		_, _ = fmt.Fprintln(out, "\nDeployed under one name, but built and merged under another — if they are the same, put the\nrule before the others:")
	}
	for _, a := range r.Aliases {
		_, _ = fmt.Fprintf(out, "  %s is %s in %s\n    - { match: { source: %q, repo: %q }, set: { service: %q } }\n", a.Service, a.Called, a.Repo, a.Source, a.Repo, a.Service)
	}

	if r.Unmapped24h > 0 {
		_, _ = fmt.Fprintf(out, "\nmissing an environment, 24h: %d — add a rule for them (`wtc explain <event-id>` shows what matched)\n", r.Unmapped24h)
		for _, t := range r.UnmappedSamples {
			_, _ = fmt.Fprintf(out, "  · %s\n", t)
		}
	}
	if r.ClockSkew24h > 0 {
		_, _ = fmt.Fprintf(out, "\nevents dated in the future: %d — check the clock and time zone of the sender\n", r.ClockSkew24h)
		for _, c := range r.ClockSkewSources {
			_, _ = fmt.Fprintf(out, "  · %s: %d, the latest dated %s — %q\n", c.Source, c.Count, localTime(c.LatestTS), c.LatestTitle)
		}
	}
	if len(r.Poll) > 0 {
		_, _ = fmt.Fprintln(out, "\npoller watermarks:")
		pw := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
		for _, p := range r.Poll {
			_, _ = fmt.Fprintf(pw, "  %s\t%s\t%s\n", p.Repo, p.Resource,
				localTime(p.Watermark))
		}
		_ = pw.Flush()
	}
	if len(r.WebhookChurn) > 0 {
		_, _ = fmt.Fprintln(out, "\nwebhook dedup_key churn (rows that should have collapsed — check the dedup_key template):")
		for _, c := range r.WebhookChurn {
			_, _ = fmt.Fprintf(out, "  %s: %d rows in %ds — %q\n", c.Source, c.Rows, c.WindowS, c.Title)
		}
	}
	if len(r.WebhookMappingErrors) > 0 {
		_, _ = fmt.Fprintln(out, "\nwebhook mapping errors (deliveries rejected — template never guessed):")
		for _, e := range r.WebhookMappingErrors {
			_, _ = fmt.Fprintf(out, "  %s: %d error(s), last %s — %s\n",
				e.Source, e.Count, localTime(e.LastAt), e.LastError)
		}
	}
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
