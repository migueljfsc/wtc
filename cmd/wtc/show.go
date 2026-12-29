package main

import (
	"cmp"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

func newShowCmd(flags *clientFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <event-id>",
		Short: "Show one event: why it failed, what a deploy brought, what set an alert off",
		Long: `Shows one event in full. For one that failed, that includes the reason the source
gave. For a deploy, it includes the objects that Flux changed, the version that worked
there before and the pull requests merged between the two. For an alert, it includes the
change that probably set it off, and the last version without one.`,
		Example: `  wtc show <Tab>   # offers the newest events
  wtc show 01KXGA0ZP6QQ9M129XYAR1KTSY`,
		Args: needArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := flags.resolve().Event(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if asJSON {
				return jsonOut(cmd, r)
			}
			return printEvent(cmd.OutOrStdout(), &r)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func printEvent(out io.Writer, r *query.EventReport) error {
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(out, format+"\n", args...) }
	e := r.Event
	line("%s", e.Title)
	where := cmp.Or(model.Names(e.Services()), e.Repo)
	if e.Deployed != nil {
		where += " " + e.Deployed.Version
	}
	if envs := e.Envs(); len(envs) > 0 {
		where = strings.TrimSpace(where + " in " + model.Names(envs))
	}
	about := []string{string(e.Status) + " " + string(e.Kind)}
	if where != "" {
		about = append(about, where)
	}
	if e.Cluster != "" && e.Cluster != e.Env {
		about = append(about, "cluster "+e.Cluster)
	}
	if e.Actor != "" {
		about = append(about, "by "+e.Actor)
	}
	line("  %s", strings.Join(append(about, localTime(e.TS)), " · "))
	version := cmp.Or(e.Artifact, e.Ref)
	if e.Source == model.SourceFlux && e.Artifact != "" && e.Ref != "" && !strings.HasSuffix(e.Artifact, "+"+e.Ref) {
		version += ", commit " + e.Ref // a chart, and where its values are
	}
	for _, part := range []string{version, e.URL, e.ID} {
		if part != "" {
			line("  %s", part)
		}
	}

	if e.Status.Broken() {
		line("\nWhy it %s", map[model.Status]string{model.StatusFailed: "failed", model.StatusDegraded: "is degraded"}[e.Status])
		line("  %s", strings.ReplaceAll(cmp.Or(r.Reason, "The source gave no reason."), "\n", "\n  "))
	}
	if r.LastAttempt != nil {
		did, because := "Done", ""
		if e.Status.Broken() {
			did = "Tried"
		}
		if r.LastReason != "" {
			because = ", when it failed because\n  " + strings.ReplaceAll(r.LastReason, "\n", "\n  ")
		}
		line("\n%s %d times, the last at %s%s", did, r.Attempts, localTime(*r.LastAttempt), because)
	}
	if len(r.Changed) > 0 {
		line("\nChanged there")
		for _, c := range r.Changed {
			line("  %s", c)
		}
	}
	printCause(line, r)
	if by, ok := e.EndedByHand(); ok {
		said := "\nMarked as over"
		if by != "" {
			said += " by " + by
		}
		if e.DurationMS == nil {
			said += ". Nobody knows when it ended"
		}
		line("%s.", said)
	}
	b := r.Brought
	if b == nil {
		return nil
	}
	if r.Previous != nil {
		before := "\nBefore it: %s, %s earlier"
		if e.Status.Broken() {
			before = "\nLast one that worked: %s, %s before"
		}
		line(before, b.Current, model.Span(e.TS.Sub(r.Previous.TS)))
	}
	switch {
	case r.Later != nil:
		line("\nWorked again: %s, %s after", r.LaterVersion(), model.Span(r.Later.TS.Sub(e.TS)))
	case e.Status.Broken():
		line("\nNo deploy has worked there since.")
	}

	if len(b.Changes) > 0 {
		heading := "New in it"
		if b.Back {
			heading = "Taken out, because it went back to an older version"
		}
		line("\n%s", heading)
	}
	w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
	for _, c := range b.Changes {
		title := c.Title
		if aside := c.Aside(b.Service); aside != "" {
			title += " (" + aside + ")"
		}
		_, _ = fmt.Fprintf(w, "  %s\t%s\t%s\n", c.Number, title, cmp.Or(c.Actor, "-"))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if cut := b.Total - len(b.Changes); cut > 0 {
		line("  and %d more", cut)
	}
	if b.CompareURL != "" && len(b.Changes) > 0 {
		line("  %s", b.CompareURL)
	}
	for _, n := range b.Notes {
		line("\n%s", strings.ToUpper(n[:1])+n[1:]+".")
	}
	return nil
}

// printCause says what probably set an alert off.
func printCause(line func(string, ...any), r *query.EventReport) {
	c := r.Cause
	if c == nil {
		return
	}
	if c.Event == nil {
		line("\n%s", c.NoneFor(r.Event))
		return
	}
	e := c.Event
	what := e.Headline()
	if e.Deployed != nil {
		what = fmt.Sprintf("%s %s %s: %s", e.Kind, model.Names(e.Services()), e.Deployed.Version, what)
		if e.Deployed.Title != "" && c.Brought > 1 {
			what += fmt.Sprintf(" and %d more", c.Brought-1)
		}
	}
	line("\nLikely cause\n  %s\n  %s\n  %s", what, strings.Join(c.Reasons, " · "), e.ID)
	switch {
	case c.Others == 1:
		line("\n1 other change would fit, see: wtc blast %s", r.Event.ID)
	case c.Others > 1:
		line("\n%d other changes would fit, see: wtc blast %s", c.Others, r.Event.ID)
	}
	if q := c.LastQuiet; q != nil {
		line("\nLast version without alerts: %s, ran %s", q.Version, model.Span(time.Duration(q.RanMS)*time.Millisecond))
	}
}
