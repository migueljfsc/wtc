package main

import (
	"os"

	"github.com/spf13/cobra"
)

// actorOf is who to name in an event: --actor, or else WTC_ACTOR. Either can be empty, which
// means nobody.
func actorOf(cmd *cobra.Command, otherwise string) string {
	if f := cmd.Flags().Lookup("actor"); f.Changed {
		return f.Value.String()
	}
	if name, ok := os.LookupEnv("WTC_ACTOR"); ok {
		return name
	}
	return otherwise
}
