package cli

import (
	"github.com/spf13/cobra"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/buildinfo"
	wpfmcp "github.com/anandrajaram21/wp-fast/internal/mcp"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

// serveMCP runs the MCP server. It never prompts: stdin/stdout belong to the protocol.
func serveMCP(cmd *cobra.Command, e *env) error {
	a, err := app.New(app.Options{Logf: e.out.Progress, Interactive: false})
	if err != nil {
		return err
	}
	return wpfmcp.Serve(cmd.Context(), a, buildinfo.String())
}

func mustSpec(s string) site.DatabaseSpec {
	spec, err := site.ParseDatabaseSpec(s)
	if err != nil {
		return site.DatabaseSpec{Engine: s}
	}
	return spec
}
