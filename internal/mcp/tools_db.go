package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/db"
	"github.com/anandrajaram21/wp-fast/internal/errs"
)

const defaultRowLimit = 200

// QueryInput configures db_query.
type QueryInput struct {
	Site  string `json:"site" jsonschema:"site name, domain, id or directory path"`
	SQL   string `json:"sql" jsonschema:"a single SQL statement; the database is 'local' and tables usually use the wp_ prefix"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum rows to return (default 200)"`
}

// ExecInput configures db_execute.
type ExecInput struct {
	Site  string `json:"site" jsonschema:"site name, domain, id or directory path"`
	SQL   string `json:"sql" jsonschema:"SQL statement(s) to execute; may modify data"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum rows to return for statements that yield rows (default 200)"`
}

// SchemaInput configures db_schema.
type SchemaInput struct {
	Site  string `json:"site" jsonschema:"site name, domain, id or directory path"`
	Table string `json:"table" jsonschema:"table name, e.g. wp_posts"`
}

// DBExportInput configures db_export.
type DBExportInput struct {
	Site string `json:"site" jsonschema:"site name, domain, id or directory path"`
	File string `json:"file,omitempty" jsonschema:"output path (.sql or .sql.gz); defaults to app/sql/<name>-<timestamp>.sql inside the site"`
}

// DBImportInput configures db_import.
type DBImportInput struct {
	Site        string `json:"site" jsonschema:"site name, domain, id or directory path"`
	File        string `json:"file" jsonschema:"path to a .sql or .sql.gz dump"`
	RewriteURLs *bool  `json:"rewrite_urls,omitempty" jsonschema:"rewrite the dump's site URL to this site's URL (default true)"`
}

// SearchReplaceInput configures search_replace.
type SearchReplaceInput struct {
	Site    string `json:"site" jsonschema:"site name, domain, id or directory path"`
	Search  string `json:"search" jsonschema:"string to find"`
	Replace string `json:"replace" jsonschema:"replacement"`
	DryRun  bool   `json:"dry_run,omitempty" jsonschema:"only count replacements"`
}

func registerDBTools(s *mcp.Server, a *app.App) {
	tool(s, "db_query", "Query database (read-only)", "Run a read-only SQL query (executed in a READ ONLY transaction) and return rows as JSON objects.", readOnly,
		func(ctx context.Context, in QueryInput) (*db.Result, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			if in.Limit < 0 {
				return nil, errs.New(errs.InvalidInput, "limit must be >= 0")
			}
			limit := in.Limit
			if limit == 0 {
				limit = defaultRowLimit
			}
			return a.Query(ctx, in.Site, in.SQL, true, limit)
		})
	tool(s, "db_execute", "Execute SQL", "Execute SQL that may modify data (INSERT/UPDATE/DELETE/DDL). Returns affected rows, or up to limit rows (default 200) for statements that return rows.", destructive,
		func(ctx context.Context, in ExecInput) (*db.Result, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			if in.Limit < 0 {
				return nil, errs.New(errs.InvalidInput, "limit must be >= 0")
			}
			limit := in.Limit
			if limit == 0 {
				limit = defaultRowLimit
			}
			return a.Query(ctx, in.Site, in.SQL, false, limit)
		})
	tool(s, "db_tables", "List tables", "List database tables with approximate row counts and sizes.", readOnly,
		func(ctx context.Context, in SiteInput) (*db.Result, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.Tables(ctx, in.Site)
		})
	tool(s, "db_schema", "Describe table", "Describe a table's columns (types, keys, defaults).", readOnly,
		func(ctx context.Context, in SchemaInput) (*db.Result, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.Schema(ctx, in.Site, in.Table)
		})
	tool(s, "db_export", "Export database", "Dump the site database to a .sql or .sql.gz file (default: app/sql/<name>-<time>.sql inside the site).", mutating,
		func(ctx context.Context, in DBExportInput) (*app.ExportResult, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.ExportDB(ctx, in.Site, in.File, nil)
		})
	tool(s, "db_import", "Import database", "Load a .sql/.sql.gz dump into the site database, replacing existing tables, then rewrite URLs to this site.", destructive,
		func(ctx context.Context, in DBImportInput) (*app.Result, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			rewrite := in.RewriteURLs == nil || *in.RewriteURLs
			return a.ImportDB(ctx, in.Site, in.File, nil, rewrite)
		})
	tool(s, "search_replace", "Search and replace", "Serialization-safe search/replace across all WordPress tables (guid column skipped). Use dry_run to count first.", destructive,
		func(ctx context.Context, in SearchReplaceInput) (*app.SearchReplaceResult, error) {
			if err := requireSite(in.Site); err != nil {
				return nil, err
			}
			return a.SearchReplace(ctx, in.Site, in.Search, in.Replace, in.DryRun)
		})
}
