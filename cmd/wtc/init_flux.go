package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/ingest/flux"
	"github.com/migueljfsc/wtc/internal/model"
)

func newInitFluxCmd() *cobra.Command {
	var (
		o     flux.AlertOptions
		check bool
		skip  []string
	)
	cmd := &cobra.Command{
		Use:   "flux --cluster <name>",
		Args:  noArgs,
		Short: "Write the Flux Alert for all namespaces with Flux objects",
		Long: `Reads the Flux objects of a cluster from kubectl and writes the Provider and the Alert
that tell wtc about them and the sources they name. An Alert has to list every
namespace, since Flux has no wildcard for them.

With --check it reads the Alerts as well, lists the objects that they leave out, and
exits with an error if there are any.

It runs on this machine only: nothing of the input is sent anywhere.`,
		Example: `  kubectl get ks,hr -A -o json | wtc init flux --cluster prod --address https://wtc.example.com > wtc-alert.yaml
  kubectl get ks,hr,alerts -A -o json | wtc init flux --check`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !check && o.Cluster == "" {
				return errors.New("--cluster is missing: the name of this cluster in wtc, which rules turn into an environment")
			}
			address, err := fluxAddress(o.Address)
			if err != nil {
				return err
			}
			o.Address = address
			if f, ok := cmd.InOrStdin().(*os.File); ok {
				if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
					return fmt.Errorf("nothing to read; pipe the Flux objects in:\n%s", cmd.Example)
				}
			}
			found, err := flux.ReadInUse(cmd.InOrStdin())
			if err != nil {
				return err
			}
			if err := found.Skip(skip); err != nil {
				return err
			}
			if check {
				return checkFluxAlert(cmd.OutOrStdout(), found, o.Name)
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "wtc's config needs a rule for the environment of this cluster, such as:\n"+
				"  - match: { source: flux, cluster: %s }\n    set:   { env: %s }\n", o.Cluster, envOf(o.Cluster))
			return found.Alert(cmd.OutOrStdout(), o)
		},
	}
	cmd.Flags().StringVar(&o.Cluster, "cluster", "", "what the cluster is called in wtc")
	cmd.Flags().StringVar(&o.Address, "address", "http://wtc.wtc.svc.cluster.local:8484", "URL of wtc, as the cluster reaches it")
	cmd.Flags().StringVar(&o.Name, "name", "wtc", "name of the Provider and the Alert")
	cmd.Flags().StringVar(&o.Namespace, "namespace", "flux-system", "namespace of the Provider and the Alert")
	cmd.Flags().StringArrayVar(&skip, "skip-namespace", nil, "glob of namespaces to leave out, such as those of previews (repeatable)")
	cmd.Flags().BoolVar(&check, "check", false, "list the objects that the Alerts in the input leave out")
	return cmd
}

// envWords are what environments are usually called.
var envWords = regexp.MustCompile(`(?i)(?:^|[^a-z])(prod|production|staging|stage|preprod|preview|uat|qa|test|dev|development)(?:[^a-z]|$)`)

// envOf guesses which environment a cluster is, for an example.
func envOf(cluster string) string {
	if m := envWords.FindStringSubmatch(cluster); m != nil {
		return m[1]
	}
	return cluster
}

// fluxAddress adds the path to the URL of a wtc server.
func fluxAddress(server string) (string, error) {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return "", fmt.Errorf("--address %q is no URL that starts with http:// or https://", server)
	}
	if strings.Trim(u.Path, "/") == "" {
		u.Path = "/ingest/flux"
	}
	return u.String(), nil
}

func checkFluxAlert(out io.Writer, found *flux.InUse, provider string) error {
	missing, err := found.NotCovered(provider)
	if err != nil {
		return err
	}
	if len(missing) == 0 {
		_, _ = fmt.Fprintf(out, "The Alert covers all %d Flux objects.\n", found.Len())
		return nil
	}
	_, _ = fmt.Fprintln(out, "wtc isn't told about these. Add them to eventSources of the Alert:")
	for _, r := range missing {
		_, _ = fmt.Fprintf(out, "  %s   # %s\n", r.EventSource(), model.Names(r.Names))
	}
	return fmt.Errorf("the Alert leaves out Flux objects in %d place(s)", len(missing))
}
