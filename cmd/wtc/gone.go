package main

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/server"
)

func newGoneCmd(flags *clientFlags) *cobra.Command {
	var req server.GoneRequest
	var asJSON, yes bool
	cmd := &cobra.Command{
		Use:   "gone",
		Short: "Say that an environment, a cluster or a service is gone",
		Long: `wtc hears when Flux, Argo CD or helm removes something, but not when a whole
cluster disappears. Without word of that, what ran there counts as running.

Lists what would be marked as gone, and with --yes records it as one removal.
What gets deployed there later counts as running again.`,
		Example: `  wtc gone --env old
  wtc gone --cluster eks-1 --yes
  wtc gone --service legacy-api --env staging,prod --yes`,
		Args: noArgs,
	}
	filter := filters{}
	for _, name := range []string{"env", "cluster", "service"} {
		filter[name] = cmd.Flags().String(name, "", dimensions[name].help+" that are gone; comma-separated")
	}
	cmd.Flags().StringVar(&req.Title, "title", "", `description (default such as "environment old is gone")`)
	cmd.Flags().String("actor", "", "who removed it (default: WTC_ACTOR, or nobody)")
	cmd.Flags().BoolVar(&yes, "yes", false, "record it")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		req.Actor = actorOf(cmd, "")
		req.Envs, req.Clusters, req.Services = splitList(*filter["env"]), splitList(*filter["cluster"]), splitList(*filter["service"])
		if len(req.Envs)+len(req.Clusters)+len(req.Services) == 0 {
			return errors.New("say what is gone: --env, --cluster or --service")
		}
		var r server.GoneResponse
		var err error
		if yes {
			r, err = flags.resolve().RecordGone(cmd.Context(), req)
		} else {
			params := url.Values{}
			if err := filter.apply(params); err != nil {
				return err
			}
			r, err = flags.resolve().Gone(cmd.Context(), params)
		}
		switch {
		case err != nil:
			return err
		case asJSON:
			return jsonOut(cmd, r)
		case len(r.Items) == 0:
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "Nothing is there, as far as wtc knows.")
			explainNothing(cmd, flags, filter.values())
			return err
		case r.ID != "":
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "recorded %s: %s (%s)\n", r.ID, r.Title, goneCount(r))
			return err
		}
		return printGone(cmd, r)
	}
	return cmd
}

// printGone shows what would be marked.
func printGone(cmd *cobra.Command, r server.GoneResponse) error {
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\n\n", r.Title)
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 2, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ENV\tCLUSTER\tSERVICE\tVERSION\tSTATUS\tSINCE")
	for _, i := range r.Items {
		since := "-"
		if !i.Since.IsZero() {
			since = localTime(i.Since)
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", cmp.Or(i.Env, "-"), cmp.Or(i.Cluster, "-"),
			cmp.Or(i.Service, "-"), cmp.Or(i.Version, "-"), cmp.Or(string(i.Status), "-"), since)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "\nNothing is recorded yet. To mark this as gone (%s), add --yes.\n", goneCount(r))
	return err
}

// goneCount says how much is gone: services if all have different names, else places.
func goneCount(r server.GoneResponse) string {
	ev := r.Event()
	n, noun := len(ev.Services()), "service"
	if n != len(r.Items) || len(r.Items) == 1 {
		n, noun = len(r.Items), "place"
	}
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}
