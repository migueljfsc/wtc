package main

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/server"
)

func newResolveCmd(flags *clientFlags) *cobra.Command {
	var at string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "resolve [event-id]...",
		Short: "Say that an alert is over",
		Long: `If nobody reported the end of an alert, for example because wtc was down at that
moment, it fires for good. This ends it. Without an id, it lists the alerts that fire.

Without --at, nobody knows when it ended, so it doesn't count for the time to recover
in wtc dora. If Alertmanager says later that it still fires, it fires again.`,
		Example: `  wtc resolve        # lists the alerts that fire
  wtc resolve <Tab>  # offers them
  wtc resolve 01KXGA0ZP6QQ9M129XYAR1KTSY --at 2h`,
		Args: cobra.ArbitraryArgs,
	}
	cmd.Flags().StringVar(&at, "at", "", "when it ended, if you know: 2h ago, or 2026-07-01T15:04:05Z")
	cmd.Flags().String("actor", "", "who says so (default: WTC_ACTOR, or nobody)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")

	cmd.RunE = func(cmd *cobra.Command, ids []string) error {
		req := server.ResolveRequest{Actor: actorOf(cmd, "")}
		if at != "" {
			var err error
			if req.At, err = parseWhen(at, time.Now()); err != nil {
				return fmt.Errorf("--at: %w", err)
			}
		}
		if len(ids) == 0 {
			if at != "" {
				return errors.New("say which alert; wtc resolve lists those that fire")
			}
			return listFiring(cmd, flags, asJSON)
		}
		for _, id := range ids {
			if upper := strings.ToUpper(id); ulidLike.MatchString(upper) {
				id = upper
			}
			r, err := flags.resolve().Resolve(cmd.Context(), id, req)
			if err != nil {
				return err
			}
			if asJSON {
				err = jsonOut(cmd, r)
			} else {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), resolved(r))
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	return cmd
}

// resolved says what became of an alert.
func resolved(r server.ResolveResponse) string {
	e := r.Event
	switch {
	case !r.Resolved:
		return e.Title + " was over already"
	case e.DurationMS == nil:
		return e.Title + " is over, nobody knows since when"
	}
	return fmt.Sprintf("%s is over since %s, after %s", e.Title, localTime(e.TS), model.Span(e.TS.Sub(e.Began())))
}

// listFiring shows the alerts that could be over.
func listFiring(cmd *cobra.Command, flags *clientFlags, asJSON bool) error {
	r, err := flags.resolve().Events(cmd.Context(), url.Values{"kind": {string(model.KindAlert)}, "status": {string(model.StatusStarted)}, "limit": {"100"}})
	switch {
	case err != nil:
		return err
	case asJSON:
		return jsonOut(cmd, r)
	case len(r.Events) == 0:
		_, err = fmt.Fprintln(cmd.OutOrStdout(), "No alert is firing.")
		return err
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 2, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tENV\tSERVICE\tSINCE\tTITLE")
	for _, e := range r.Events {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.ID, cmp.Or(e.Env, "-"), cmp.Or(e.Service, "-"), localTime(e.TS), e.Title)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if r.NextCursor != "" {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "These are the newest 100.")
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), "\nIf one of them is over: wtc resolve <id>")
	return err
}
