package cli

import (
	"github.com/spf13/cobra"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/buildinfo"
	wpfmcp "github.com/anandrajaram21/wp-fast/internal/mcp"
)

// serveMCP runs the MCP server. It never prompts: stdin/stdout belong to the protocol.
func serveMCP(cmd *cobra.Command, e *env) error {
	// Never write CLI error JSON to stdout on MCP failure (stdout belongs to JSON-RPC).
	e.out.JSON = false
	a, err := app.New(app.Options{Logf: e.out.Progress, Interactive: false})
	if err != nil {
		return err
	}
	return wpfmcp.Serve(cmd.Context(), a, buildinfo.String())
}
