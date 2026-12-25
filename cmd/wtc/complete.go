package main

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// What the shell offers on Tab. The names come from the server, so they are the
// ones the ledger knows.

// completionTimeout keeps Tab quick when the server is away.
const completionTimeout = 2 * time.Second

// addCompletion sets up every command below root. File names are offered only
// where a file is wanted.
func addCompletion(root *cobra.Command, flags *clientFlags) {
	root.CompletionOptions.SetDefaultShellCompDirective(cobra.ShellCompDirectiveNoFileComp)
	when := oneOf("1h", "24h", "7d", "30d", "today", "yesterday")
	byFlag := map[string]cobra.CompletionFunc{
		"config": files, "capture-dir": files, "out": files,
		"since": when, "until": when, "at": when,
		"format": oneOf("csv", "json", "ndjson"),
	}
	for name := range dimensions {
		byFlag[name] = flags.names(name)
	}
	for _, cmd := range root.Commands() {
		for name, fn := range byFlag {
			if cmd.Flags().Lookup(name) != nil {
				_ = cmd.RegisterFlagCompletionFunc(name, fn) // fails only for a flag that isn't there
			}
		}
		switch cmd.Name() {
		case "diff", "pending":
			cmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, typed string) ([]string, cobra.ShellCompDirective) {
				if len(args) >= 2 {
					return nil, cobra.ShellCompDirectiveNoFileComp
				}
				envs := without(flags.known(cmd, "env"), args)
				return startingWith(typed, envs), cobra.ShellCompDirectiveNoFileComp
			}
		case "backup", "wrap":
			cmd.ValidArgsFunction = files
		}
	}
}

// names completes a dimension's names, also as a comma-separated list.
func (f *clientFlags) names(dimension string) cobra.CompletionFunc {
	return func(cmd *cobra.Command, _ []string, typed string) ([]string, cobra.ShellCompDirective) {
		// Of a list, only the last name is still being typed.
		at := strings.LastIndex(typed, ",") + 1
		given, last := typed[:at], typed[at:]
		names := startingWith(last, without(f.known(cmd, dimension), splitList(given)))
		for i := range names {
			names[i] = given + names[i]
		}
		return names, cobra.ShellCompDirectiveNoFileComp
	}
}

// known lists the names of a dimension, or none when the server doesn't answer.
func (f *clientFlags) known(cmd *cobra.Command, dimension string) []string {
	switch dimension {
	case "kind":
		return model.Kinds()
	case "status":
		return model.Statuses()
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), completionTimeout)
	defer cancel()
	facets, err := f.resolve().Facets(ctx)
	if err != nil {
		facets = store.Facets{}
	}
	return dimensions[dimension].known(&facets)
}

func oneOf(names ...string) cobra.CompletionFunc {
	return func(_ *cobra.Command, _ []string, typed string) ([]string, cobra.ShellCompDirective) {
		return startingWith(typed, names), cobra.ShellCompDirectiveNoFileComp
	}
}

func files(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveDefault
}

func startingWith(typed string, names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return !strings.HasPrefix(strings.ToLower(n), strings.ToLower(typed))
	})
}

func without(names, taken []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(taken, n) })
}
