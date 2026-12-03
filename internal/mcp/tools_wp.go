package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anandrajaram21/wp-fast/internal/app"
)

// WPCLIInput configures wp_cli.
type WPCLIInput struct {
	Site string   `json:"site" jsonschema:"site name, domain, id or directory path"`
	Args []string `json:"args" jsonschema:"WP-CLI arguments exactly as after 'wp', e.g. [\"plugin\",\"list\",\"--format=json\"]"`
}

// EvalInput configures php_eval.
type EvalInput struct {
	Site string `json:"site" jsonschema:"site name, domain, id or directory path"`
	Code string `json:"code" jsonschema:"PHP code to run with WordPress loaded (the opening <?php tag is optional); echo output to return it"`
}

// LoginInput configures login_url.
type LoginInput struct {
	Site     string `json:"site" jsonschema:"site name, domain, id or directory path"`
	User     string `json:"user,omitempty" jsonschema:"username, email or id to log in as (default: first administrator)"`
	Redirect string `json:"redirect,omitempty" jsonschema:"page to land on after login, e.g. /wp-admin/plugins.php (default wp-admin)"`
}

func registerWPTools(s *mcp.Server, a *app.App) {
	tool(s, "wp_cli", "Run WP-CLI", "Run any WP-CLI command against a site and capture stdout/stderr/exit code. Prefer --format=json where supported.", openWorldDestructive,
		func(ctx context.Context, in WPCLIInput) (*app.WPOutput, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.WPCapture(ctx, in.Site, in.Args)
		})
	tool(s, "php_eval", "Run PHP in WordPress", "Execute PHP code inside the loaded WordPress environment (all WP functions available) and return its output.", openWorldDestructive,
		func(ctx context.Context, in EvalInput) (*app.WPOutput, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.EvalPHP(ctx, in.Site, in.Code)
		})
	tool(s, "login_url", "Admin login link", "Create a one-time URL (valid 5 minutes) that logs a browser into wp-admin. Open it with a browser tool.", mutating,
		func(ctx context.Context, in LoginInput) (*app.LoginResult, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.Login(ctx, in.Site, in.User, in.Redirect)
		})
}
