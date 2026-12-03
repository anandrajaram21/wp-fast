package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anandrajaram21/wp-fast/internal/app"
)

// MailListInput configures mail_list.
type MailListInput struct {
	Site  string `json:"site,omitempty" jsonschema:"only mail sent by this site (default: all sites)"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum messages (default 25)"`
}

// MailListOutput wraps captured messages.
type MailListOutput struct {
	Messages []app.MailMessage `json:"messages"`
}

// MailReadInput configures mail_read.
type MailReadInput struct {
	ID string `json:"id,omitempty" jsonschema:"message id from mail_list, or 'latest' (default)"`
}

// MailClearInput configures mail_clear.
type MailClearInput struct {
	Site string `json:"site,omitempty" jsonschema:"only delete mail sent by this site (default: all)"`
}

// OKOutput acknowledges an action.
type OKOutput struct {
	OK bool `json:"ok"`
}

// LogsInput configures logs.
type LogsInput struct {
	Site     string   `json:"site" jsonschema:"site name, domain, id or directory path"`
	Services []string `json:"services,omitempty" jsonschema:"logs to read: php, fpm, mysql, access, web (default all)"`
	Lines    int      `json:"lines,omitempty" jsonschema:"lines per log (default 100)"`
}

// LogsOutput maps log names to their tails.
type LogsOutput struct {
	Logs map[string]string `json:"logs"`
}

// BlueprintsOutput wraps saved blueprints.
type BlueprintsOutput struct {
	Blueprints []app.Blueprint `json:"blueprints"`
}

// BlueprintSaveInput configures blueprint_save.
type BlueprintSaveInput struct {
	Site string `json:"site" jsonschema:"site to save as a template"`
	Name string `json:"name" jsonschema:"blueprint name (lowercase letters, digits, dashes)"`
}

func registerMiscTools(s *mcp.Server, a *app.App) {
	tool(s, "mail_list", "List captured email", "List emails captured from sites (nothing is really delivered), newest first.", readOnly,
		func(ctx context.Context, in MailListInput) (MailListOutput, error) {
			msgs, err := a.MailList(ctx, in.Site, in.Limit)
			if msgs == nil {
				msgs = []app.MailMessage{}
			}
			return MailListOutput{Messages: msgs}, err
		})
	tool(s, "mail_read", "Read captured email", "Read one captured email including text and HTML bodies (e.g. to follow a password-reset link).", readOnly,
		func(ctx context.Context, in MailReadInput) (*app.MailMessage, error) {
			return a.MailRead(ctx, "", in.ID)
		})
	tool(s, "mail_clear", "Delete captured email", "Delete captured emails for one site or all sites.", destructive,
		func(ctx context.Context, in MailClearInput) (OKOutput, error) {
			err := a.MailClear(ctx, in.Site)
			return OKOutput{OK: err == nil}, err
		})
	tool(s, "logs", "Read logs", "Read the last lines of a site's logs: php (PHP errors), fpm, mysql, access (HTTP requests), web (router errors).", readOnly,
		func(_ context.Context, in LogsInput) (LogsOutput, error) {
			n := in.Lines
			if n <= 0 {
				n = 100
			}
			logs, err := a.Logs(in.Site, in.Services, n)
			return LogsOutput{Logs: logs}, err
		})
	tool(s, "doctor", "Diagnose", "Check HTTPS trust, hosts entries, the daemon and every site; failed checks include a fix.", readOnly,
		func(ctx context.Context, _ struct{}) (*app.Report, error) { return a.Doctor(ctx), nil })
	tool(s, "blueprint_list", "List blueprints", "List saved site blueprints (templates for site_create).", readOnly,
		func(context.Context, struct{}) (BlueprintsOutput, error) {
			bps, err := a.Blueprints()
			return BlueprintsOutput{Blueprints: bps}, err
		})
	tool(s, "blueprint_save", "Save blueprint", "Save a site (files + database) as a blueprint for creating new sites.", mutating,
		func(ctx context.Context, in BlueprintSaveInput) (*app.Blueprint, error) {
			return a.SaveBlueprint(ctx, in.Site, in.Name)
		})
}
