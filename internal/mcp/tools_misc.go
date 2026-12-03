package mcp

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/errs"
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
	Site string `json:"site,omitempty" jsonschema:"scope 'latest' to mail sent by this site (default: all sites)"`
	ID   string `json:"id,omitempty" jsonschema:"message id from mail_list, or 'latest' (default)"`
}

// MailClearInput configures mail_clear.
type MailClearInput struct {
	Site    string `json:"site,omitempty" jsonschema:"only delete mail sent by this site; omit with confirm=true to clear all sites"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"required (true) when site is omitted to clear mail across all sites"`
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

// BlueprintDeleteInput configures blueprint_delete.
type BlueprintDeleteInput struct {
	Name    string `json:"name" jsonschema:"blueprint name to delete"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"must be true; deletion is irreversible"`
}

// ConfigOutput wraps global wpf configuration.
type ConfigOutput struct {
	Config map[string]any `json:"config"`
}

// ConfigSetInput configures config_set.
type ConfigSetInput struct {
	Key   string `json:"key" jsonschema:"global setting name (e.g. default_php, default_database, tld, http_port, https_port)"`
	Value string `json:"value" jsonschema:"new setting value"`
}

func registerMiscTools(s *mcp.Server, a *app.App) {
	tool(s, "mail_list", "List captured email", "List emails captured from sites (nothing is really delivered), newest first.", readOnly,
		func(ctx context.Context, in MailListInput) (MailListOutput, error) {
			if in.Limit < 0 {
				return MailListOutput{}, errs.New(errs.InvalidInput, "limit must be >= 0")
			}
			msgs, err := a.MailList(ctx, in.Site, in.Limit)
			if msgs == nil {
				msgs = []app.MailMessage{}
			}
			return MailListOutput{Messages: msgs}, err
		})
	tool(s, "mail_read", "Read captured email", "Read one captured email including text and HTML bodies (e.g. to follow a password-reset link).", readOnly,
		func(ctx context.Context, in MailReadInput) (*app.MailMessage, error) {
			return a.MailRead(ctx, in.Site, in.ID)
		})
	tool(s, "mail_clear", "Delete captured email", "Delete captured emails for one site, or for all sites when site is omitted and confirm=true.", destructive,
		func(ctx context.Context, in MailClearInput) (OKOutput, error) {
			if strings.TrimSpace(in.Site) == "" && !in.Confirm {
				return OKOutput{}, errs.New(errs.InvalidInput, "refusing to clear mail for all sites without confirm=true").WithHint("pass a site name, or set confirm=true to clear all sites")
			}
			err := a.MailClear(ctx, in.Site)
			return OKOutput{OK: err == nil}, err
		})
	tool(s, "logs", "Read logs", "Read the last lines of a site's logs: php (PHP errors), fpm, mysql, access (HTTP requests), web (router errors).", readOnly,
		func(_ context.Context, in LogsInput) (LogsOutput, error) {
			if err := requireSite(in.Site); err != nil {
				return LogsOutput{}, err
			}
			if in.Lines < 0 {
				return LogsOutput{}, errs.New(errs.InvalidInput, "lines must be >= 0")
			}
			n := in.Lines
			if n == 0 {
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
			if bps == nil {
				bps = []app.Blueprint{}
			}
			return BlueprintsOutput{Blueprints: bps}, err
		})
	tool(s, "blueprint_save", "Save blueprint", "Save a site (files + database) as a blueprint for creating new sites.", mutating,
		func(ctx context.Context, in BlueprintSaveInput) (*app.Blueprint, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.SaveBlueprint(ctx, in.Site, in.Name)
		})
	tool(s, "blueprint_delete", "Delete blueprint", "Delete a saved blueprint. Irreversible: requires confirm=true.", destructive,
		func(_ context.Context, in BlueprintDeleteInput) (OKOutput, error) {
			if strings.TrimSpace(in.Name) == "" {
				return OKOutput{}, errs.New(errs.InvalidInput, "blueprint name is required")
			}
			if !in.Confirm {
				return OKOutput{}, errs.New(errs.InvalidInput, "refusing to delete blueprint %q without confirm=true", in.Name).WithHint("set confirm to true to delete the blueprint")
			}
			err := a.DeleteBlueprint(in.Name)
			return OKOutput{OK: err == nil}, err
		})
	tool(s, "runtime_list", "List runtimes", "List installed and downloadable runtime versions (PHP, MySQL, MariaDB, Mailpit, WP-CLI).", readOnly,
		func(context.Context, struct{}) (*app.RuntimeListResult, error) {
			return a.RuntimesList()
		})
	tool(s, "config_get", "Get configuration", "Read effective global wpf configuration (~/.wpf/config.json).", readOnly,
		func(context.Context, struct{}) (ConfigOutput, error) {
			m, err := a.ConfigMap()
			return ConfigOutput{Config: m}, err
		})
	tool(s, "config_set", "Set configuration", "Change a global wpf setting in ~/.wpf/config.json. Port changes restart the daemon.", mutating,
		func(ctx context.Context, in ConfigSetInput) (ConfigOutput, error) {
			m, err := a.ConfigSet(ctx, in.Key, in.Value)
			return ConfigOutput{Config: m}, err
		})
	tool(s, "daemon_status", "Daemon status", "Check whether the background wpf daemon (wpfd) is running and list its active sites and ports.", readOnly,
		func(ctx context.Context, _ struct{}) (*app.DaemonStatusResult, error) {
			return a.DaemonStatus(ctx)
		})
}
