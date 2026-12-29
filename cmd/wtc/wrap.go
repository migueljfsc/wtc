package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/wrap"
)

func newWrapCmd(flags *clientFlags) *cobra.Command {
	var opts wrap.Options

	cmd := &cobra.Command{
		Use:   "wrap [flags] -- <command...>",
		Short: "Run a command and record its lifecycle as a change event",
		Long: `Records a started event, runs the command with inherited stdio, then
records succeeded/failed with the duration and exit code. helm upgrade/install,
helm rollback/uninstall, kubectl set image, kubectl rollout undo and terraform
apply/destroy are recognized and enriched (service, namespace, chart, images, change
counts). So are the usual tools for database migrations, such as flyway, liquibase, goose,
alembic, prisma and rails: the event is a schema_change that names the migrations. A run
that changed nothing stays out of the log. The event names who ran the command. A dead wtc server never blocks the command.`,
		Example: `  wtc wrap --env pr-123 -- helm upgrade pr-123 ./chart -n pr-123
  wtc wrap --env prod -- kubectl rollout undo deployment/api -n shop
  wtc wrap --env prod -- terraform apply -auto-approve
  wtc wrap --env prod --service orders -- flyway migrate
  wtc wrap --env prod --kind schema_change -- psql -f 0042_add_index.sql`,
		DisableFlagsInUseLine: true,
		Args:                  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.Kind != "" {
				if err := checkName("kind", opts.Kind, model.Kinds()); err != nil {
					return err
				}
			}
			// Everything after -- is the wrapped command.
			if dash := cmd.ArgsLenAtDash(); dash >= 0 {
				args = args[dash:]
			}
			opts.Actor = actorOf(cmd, wrap.Actor())
			code := wrap.Run(cmd.Context(), flags.resolve(), opts, args, os.Stdout, os.Stderr)
			if code != 0 {
				// Propagate the wrapped command's exit code transparently.
				os.Exit(code)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.Env, "env", "", "environment the change targets (e.g. pr-123)")
	f.StringVar(&opts.Cluster, "cluster", "", "cluster it runs on, for an environment with several")
	f.StringVar(&opts.Service, "service", "", "override the sniffed service name")
	f.StringVar(&opts.Kind, "kind", "", "override the event kind, e.g. schema_change for a tool that isn't recognized")
	f.StringVar(&opts.Title, "title", "", "override the event title (default: the command line)")
	f.String("actor", "", "who runs it, empty for nobody (default: WTC_ACTOR, or who started the pipeline or is logged in)")
	return cmd
}
