// Package mcp exposes wpf as a Model Context Protocol server (`wpf mcp`), so agents can manage
// local WordPress sites, run WP-CLI and PHP, query databases, log in to wp-admin and read
// captured email. Every tool is a thin adapter over internal/app.
package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/errs"
)

const instructions = `wpf manages local WordPress sites that run natively (PHP-FPM + MySQL/MariaDB) at HTTPS .local domains.

- "site" parameters accept a site name, domain, id or directory path. Call site_list to discover sites.
- Tools that need a running site (wp_cli, php_eval, db_*, login_url, ...) start it automatically.
- To use wp-admin, call login_url and open the returned one-time URL with a browser tool.
- Outgoing email is captured, never delivered: use mail_list / mail_read to verify emails (password resets, notifications).
- On failure, tool results are errors whose text is JSON {"code","message","hint"}; the hint says how to fix it.`

// NewServer builds the MCP server backed by a. The App must be non-interactive.
func NewServer(a *app.App, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "wpf", Title: "wpf local WordPress", Version: version}, &mcp.ServerOptions{Instructions: instructions})
	registerSiteTools(s, a)
	registerWPTools(s, a)
	registerDBTools(s, a)
	registerMiscTools(s, a)
	registerResources(s, a)
	return s
}

// Serve runs a stdio MCP server until the client disconnects or ctx ends.
func Serve(ctx context.Context, a *app.App, version string) error {
	return NewServer(a, version).Run(ctx, &mcp.StdioTransport{})
}

// hints describes a tool's side effects for MCP tool annotations.
type hints int

const (
	readOnly hints = iota
	idempotent
	mutating
	openWorldMutating
	destructive
	openWorldDestructive
)

func annotations(h hints, title string) *mcp.ToolAnnotations {
	t, f := true, false
	switch h {
	case readOnly:
		return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &f}
	case idempotent:
		return &mcp.ToolAnnotations{Title: title, DestructiveHint: &f, IdempotentHint: true, OpenWorldHint: &f}
	case openWorldMutating:
		return &mcp.ToolAnnotations{Title: title, DestructiveHint: &f, OpenWorldHint: &t}
	case destructive:
		return &mcp.ToolAnnotations{Title: title, DestructiveHint: &t, OpenWorldHint: &f}
	case openWorldDestructive:
		return &mcp.ToolAnnotations{Title: title, DestructiveHint: &t, OpenWorldHint: &t}
	default:
		return &mcp.ToolAnnotations{Title: title, DestructiveHint: &f, OpenWorldHint: &f}
	}
}

func requireSite(site string) error {
	if strings.TrimSpace(site) == "" {
		return errs.New(errs.InvalidInput, "site is required").WithHint("call site_list to see available sites")
	}
	return nil
}

// tool registers a typed tool whose errors become structured tool-error results.
func tool[In, Out any](s *mcp.Server, name, title, desc string, h hints, fn func(context.Context, In) (Out, error)) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc, Annotations: annotations(h, title)},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			out, err := fn(ctx, in)
			if err != nil {
				var zero Out
				return errorResult(err), zero, nil
			}
			return nil, out, nil
		})
}

func errorResult(err error) *mcp.CallToolResult {
	b, _ := json.Marshal(errs.As(err))
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}
