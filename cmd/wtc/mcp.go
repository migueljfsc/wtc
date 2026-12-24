package main

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/mcpserver"
)

func newMCPCmd(flags *clientFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Let an AI assistant ask wtc questions (MCP over stdin/stdout)",
		Long: `Speaks the Model Context Protocol on stdin and stdout, so an assistant such as
Claude Code or Cursor can ask what changed, where a commit is, how environments
differ and what probably caused an alert. The assistant starts it; there is
nothing to run by hand.

It can only look, whatever the token. Prefer one from auth.read_tokens, so the
token in the assistant's config can't change anything either.`,
		Example: `  claude mcp add wtc -e WTC_SERVER=https://wtc.example.com -e WTC_API_TOKEN=... -- wtc mcp`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return mcpserver.New(flags.resolve(), version).Run(cmd.Context(), &mcp.StdioTransport{})
		},
	}
}
