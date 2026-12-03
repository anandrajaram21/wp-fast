package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/errs"
)

// SiteInput identifies a site.
type SiteInput struct {
	Site string `json:"site" jsonschema:"site name, domain, id or directory path"`
}

// SitesOutput wraps the site list.
type SitesOutput struct {
	Sites []app.SiteSummary `json:"sites"`
}

// CreateInput configures site_create.
type CreateInput struct {
	Name          string `json:"name" jsonschema:"site name: lowercase letters, digits and dashes; the domain becomes <name>.local"`
	Dir           string `json:"dir,omitempty" jsonschema:"directory for the site; defaults to ~/Sites/<name>"`
	Domain        string `json:"domain,omitempty" jsonschema:"custom domain, e.g. shop.local"`
	PHP           string `json:"php,omitempty" jsonschema:"PHP version, e.g. 8.3 or 8.4"`
	Database      string `json:"database,omitempty" jsonschema:"database engine:version, e.g. mysql:8.4 or mariadb:11.4"`
	HTTPS         *bool  `json:"https,omitempty" jsonschema:"serve over HTTPS (default true)"`
	Title         string `json:"title,omitempty" jsonschema:"site title"`
	AdminUser     string `json:"admin_user,omitempty" jsonschema:"admin username (default admin)"`
	AdminPassword string `json:"admin_password,omitempty" jsonschema:"admin password (default password)"`
	AdminEmail    string `json:"admin_email,omitempty" jsonschema:"admin email"`
	WordPress     string `json:"wordpress,omitempty" jsonschema:"WordPress version (default latest)"`
	Multisite     string `json:"multisite,omitempty" jsonschema:"subdirectory or subdomain to create a multisite network"`
	TablePrefix   string `json:"table_prefix,omitempty" jsonschema:"WordPress table prefix (default wp_)"`
	SQL           string `json:"sql,omitempty" jsonschema:"path to a .sql or .sql.gz dump to import after creation"`
	NoStart       bool   `json:"no_start,omitempty" jsonschema:"create files and database without leaving the site running"`
	NoAgentFiles  bool   `json:"no_agent_files,omitempty" jsonschema:"skip writing per-site AGENTS.md / CLAUDE.md / .mcp.json"`
	Blueprint     string `json:"blueprint,omitempty" jsonschema:"create from a saved blueprint (see blueprint_list)"`
	VIP           bool   `json:"vip,omitempty" jsonschema:"make a WordPress VIP site: VIP platform mu-plugins, VIP wp-config constants, sunrise for multisite"`
	VIPRepo       string `json:"vip_repo,omitempty" jsonschema:"path of a VIP application repository; its themes, plugins, client-mu-plugins, vip-config, images, languages and private dirs are symlinked into wp-content (implies vip)"`
	VIPMUPlugins  string `json:"vip_mu_plugins,omitempty" jsonschema:"vip-go-mu-plugins-built branch, tag or commit to pin (default master; implies vip)"`
}

// InitInput configures site_init.
type InitInput struct {
	Dir          string `json:"dir" jsonschema:"existing directory to adopt as a wpf site"`
	Name         string `json:"name,omitempty" jsonschema:"site name (default derived from dir)"`
	Domain       string `json:"domain,omitempty" jsonschema:"custom domain, e.g. shop.local"`
	PHP          string `json:"php,omitempty" jsonschema:"PHP version, e.g. 8.3 or 8.4"`
	Database     string `json:"database,omitempty" jsonschema:"database engine:version, e.g. mysql:8.4 or mariadb:11.4"`
	HTTPS        *bool  `json:"https,omitempty" jsonschema:"serve over HTTPS (default true)"`
	Multisite    string `json:"multisite,omitempty" jsonschema:"subdirectory or subdomain to configure a multisite network"`
	NoStart      bool   `json:"no_start,omitempty" jsonschema:"register and configure without starting"`
	NoAgentFiles bool   `json:"no_agent_files,omitempty" jsonschema:"skip writing per-site AGENTS.md / CLAUDE.md / .mcp.json"`
	VIP          bool   `json:"vip,omitempty" jsonschema:"make a WordPress VIP site: VIP platform mu-plugins, VIP wp-config constants, sunrise for multisite"`
	VIPRepo      string `json:"vip_repo,omitempty" jsonschema:"path of a VIP application repository; its themes, plugins, client-mu-plugins, vip-config, images, languages and private dirs are symlinked into wp-content (implies vip)"`
	VIPMUPlugins string `json:"vip_mu_plugins,omitempty" jsonschema:"vip-go-mu-plugins-built branch, tag or commit to pin (default master; implies vip)"`
}

// DeleteInput configures site_delete.
type DeleteInput struct {
	Site      string `json:"site" jsonschema:"site name, domain, id or directory path"`
	KeepFiles bool   `json:"keep_files,omitempty" jsonschema:"unregister the site but keep its directory and database files"`
	Confirm   bool   `json:"confirm,omitempty" jsonschema:"must be true; deletion is irreversible"`
}

// CloneInput configures site_clone.
type CloneInput struct {
	Site    string `json:"site" jsonschema:"site to clone"`
	NewName string `json:"new_name" jsonschema:"name of the new site"`
	Dir     string `json:"dir,omitempty" jsonschema:"directory for the clone; defaults to a sibling of the source"`
}

// ExportInput configures site_export.
type ExportInput struct {
	Site string `json:"site" jsonschema:"site name, domain, id or directory path"`
	File string `json:"file,omitempty" jsonschema:"output .zip path; defaults to <name>-<timestamp>.zip in the server's working directory"`
}

// ImportInput configures site_import.
type ImportInput struct {
	Source   string `json:"source" jsonschema:"path to a .zip archive or directory containing WordPress files and optionally a .sql dump"`
	Name     string `json:"name,omitempty" jsonschema:"name for the new site (default derived from the source)"`
	Dir      string `json:"dir,omitempty" jsonschema:"directory for the new site; defaults to ~/Sites/<name>"`
	Domain   string `json:"domain,omitempty" jsonschema:"custom domain for the imported site"`
	PHP      string `json:"php,omitempty" jsonschema:"PHP version override, e.g. 8.3"`
	Database string `json:"database,omitempty" jsonschema:"database engine:version override, e.g. mysql:8.4"`
	HTTPS    *bool  `json:"https,omitempty" jsonschema:"serve over HTTPS (default true)"`
}

// SetInput configures site_set.
type SetInput struct {
	Site     string    `json:"site" jsonschema:"site name, domain, id or directory path"`
	PHP      *string   `json:"php,omitempty" jsonschema:"new PHP version, e.g. 8.3"`
	Domain   *string   `json:"domain,omitempty" jsonschema:"new domain; URLs in the database are rewritten"`
	HTTPS    *bool     `json:"https,omitempty" jsonschema:"enable or disable HTTPS; URLs in the database are rewritten"`
	Database *string   `json:"database,omitempty" jsonschema:"new database engine:version; data is migrated via dump/import"`
	Aliases  *[]string `json:"aliases,omitempty" jsonschema:"additional hostnames routed to this site (replaces existing aliases)"`
	VIP      *bool     `json:"vip,omitempty" jsonschema:"turn WordPress VIP mode on or off; an existing mu-plugins dir is moved to mu-plugins.pre-vip and restored when turned off"`
	VIPRepo  *string   `json:"vip_repo,omitempty" jsonschema:"link this VIP application repository into wp-content (implies vip=true); refused if it would replace non-stock files"`
	VIPMU    *string   `json:"vip_mu_plugins,omitempty" jsonschema:"re-pin VIP's mu-plugins to a branch, tag or commit, e.g. master for the newest (implies vip=true)"`
}

func sitesDir(name string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Sites", name)
}

func registerSiteTools(s *mcp.Server, a *app.App) {
	tool(s, "site_list", "List sites", "List all local WordPress sites with status, URL, PHP and database versions.", readOnly,
		func(ctx context.Context, _ struct{}) (SitesOutput, error) {
			sites, err := a.List(ctx)
			if sites == nil {
				sites = []app.SiteSummary{}
			}
			return SitesOutput{Sites: sites}, err
		})
	tool(s, "site_info", "Site details", "Full details of a site: status, URLs, paths, PHP/WordPress versions, database credentials, log file paths.", readOnly,
		func(ctx context.Context, in SiteInput) (*app.SiteInfo, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.Info(ctx, in.Site)
		})
	tool(s, "site_create", "Create site", "Create, install and start a new WordPress site (HTTPS, admin user, pretty permalinks; vip=true for a WordPress VIP site). Returns the site, admin credentials and a one-time login URL.", openWorldMutating,
		func(ctx context.Context, in CreateInput) (*app.CreateResult, error) {
			o := app.CreateOptions{
				Name: in.Name, Dir: in.Dir, Domain: in.Domain, PHP: in.PHP, Database: in.Database, HTTPS: in.HTTPS,
				Title: in.Title, AdminUser: in.AdminUser, AdminPassword: in.AdminPassword, AdminEmail: in.AdminEmail,
				WordPress: in.WordPress, Multisite: in.Multisite, TablePrefix: in.TablePrefix, SQL: in.SQL,
				NoStart: in.NoStart, NoAgentFiles: in.NoAgentFiles,
				VIP: in.VIP, VIPRepo: in.VIPRepo, VIPMUPlugins: in.VIPMUPlugins,
			}
			if o.Dir == "" && o.Name != "" {
				o.Dir = sitesDir(o.Name)
			}
			if in.Blueprint != "" {
				return a.CreateFromBlueprint(ctx, in.Blueprint, o)
			}
			return a.Create(ctx, o)
		})
	tool(s, "site_init", "Adopt directory as site", "Register an existing directory (with or without WordPress) as a wpf site and start it.", openWorldMutating,
		func(ctx context.Context, in InitInput) (*app.CreateResult, error) {
			if strings.TrimSpace(in.Dir) == "" {
				return nil, errs.New(errs.InvalidInput, "dir is required").WithHint("pass the directory path to adopt")
			}
			return a.Create(ctx, app.CreateOptions{
				Dir: in.Dir, Name: in.Name, Domain: in.Domain, PHP: in.PHP, Database: in.Database,
				HTTPS: in.HTTPS, Multisite: in.Multisite, NoStart: in.NoStart, NoAgentFiles: in.NoAgentFiles,
				VIP: in.VIP, VIPRepo: in.VIPRepo, VIPMUPlugins: in.VIPMUPlugins,
				Adopt: true,
			})
		})
	tool(s, "site_start", "Start site", "Start a site's PHP and database servers (no-op if running).", idempotent,
		func(ctx context.Context, in SiteInput) (*app.Result, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.Start(ctx, in.Site)
		})
	tool(s, "site_stop", "Stop site", "Stop a site's PHP and database servers (no-op if stopped).", idempotent,
		func(ctx context.Context, in SiteInput) (*app.Result, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.Stop(ctx, in.Site)
		})
	tool(s, "site_restart", "Restart site", "Restart a site's PHP and database servers (e.g. after editing conf/php/*.ini).", mutating,
		func(ctx context.Context, in SiteInput) (*app.Result, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.Restart(ctx, in.Site)
		})
	tool(s, "site_delete", "Delete site", "Stop and delete a site including its files and database. Irreversible: requires confirm=true.", destructive,
		func(ctx context.Context, in DeleteInput) (*app.DeleteResult, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			if !in.Confirm {
				return nil, errs.New(errs.InvalidInput, "refusing to delete %q without confirm=true", in.Site).WithHint("deletion is irreversible; set confirm to true, or keep_files to preserve the directory")
			}
			return a.Delete(ctx, in.Site, in.KeepFiles)
		})
	tool(s, "site_clone", "Clone site", "Duplicate a site (files and database) under a new name and domain, rewriting URLs.", mutating,
		func(ctx context.Context, in CloneInput) (*app.CreateResult, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.CloneSite(ctx, in.Site, app.CreateOptions{Name: in.NewName, Dir: in.Dir})
		})
	tool(s, "site_export", "Export site", "Export a site (files + fresh database dump + wpf.json) to a portable .zip.", mutating,
		func(ctx context.Context, in ExportInput) (*app.ExportResult, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.ExportSite(ctx, in.Site, in.File)
		})
	tool(s, "site_import", "Import site", "Create a new site from a .zip or directory (a wpf export or any WordPress backup with an optional .sql dump). URLs are rewritten to the new domain.", openWorldMutating,
		func(ctx context.Context, in ImportInput) (*app.CreateResult, error) {
			// Never fall back to the MCP server's working directory: default to ~/Sites/<name>,
			// including when the name is derived from the source.
			return a.ImportSite(ctx, app.ImportOptions{
				Source:    in.Source,
				ParentDir: sitesDir(""),
				CreateOptions: app.CreateOptions{
					Name: in.Name, Dir: in.Dir, Domain: in.Domain, PHP: in.PHP, Database: in.Database, HTTPS: in.HTTPS,
				},
			})
		})
	tool(s, "site_set", "Change site settings", "Change a site's PHP version, domain, HTTPS, aliases, database engine or WordPress VIP mode (vip, vip_repo, vip_mu_plugins). Database URLs and data are migrated automatically.", openWorldMutating,
		func(ctx context.Context, in SetInput) (*app.Result, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.Set(ctx, in.Site, app.SetOptions{
				PHP: in.PHP, Domain: in.Domain, HTTPS: in.HTTPS, Database: in.Database, Aliases: in.Aliases,
				VIP: in.VIP, VIPRepo: in.VIPRepo, VIPMUPlugins: in.VIPMU,
			})
		})
}
