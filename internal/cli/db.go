package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/anandrajaram21/wp-fast/internal/db"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/output"
	"github.com/anandrajaram21/wp-fast/internal/privileged"
)

func dbCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "db",
		Short: "Query, export, import and inspect a site's database",
	}
	cmd.AddCommand(dbQueryCmd(e), dbTablesCmd(e), dbSchemaCmd(e), dbExportCmd(e), dbImportCmd(e), dbSearchReplaceCmd(e), dbShellCmd(e), dbInfoCmd(e))
	return cmd
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max-3]) + "..."
}

func renderRows(w io.Writer, r *db.Result) {
	st := output.StyleFor(w)
	if r.Columns == nil {
		fmt.Fprintf(w, "%s %d row(s) affected\n", st.OK(), r.RowsAffected)
		return
	}
	rows := make([][]string, 0, len(r.Rows))
	for _, row := range r.Rows {
		line := make([]string, len(r.Columns))
		for i, c := range r.Columns {
			if row[c] == nil {
				line[i] = st.Dim("NULL")
				continue
			}
			v := strings.ReplaceAll(fmt.Sprint(row[c]), "\n", "\\n")
			line[i] = truncateRunes(v, 80)
		}
		rows = append(rows, line)
	}
	output.Table(w, r.Columns, rows)
	if r.Truncated {
		fmt.Fprintf(w, "%s\n", st.Dim(fmt.Sprintf("(showing first %d rows; use --limit)", r.RowCount)))
	}
}

func dbQueryCmd(e *env) *cobra.Command {
	var write bool
	var limit int
	cmd := &cobra.Command{
		Use:   "query [sql]",
		Short: "Run SQL (read-only unless --write). SQL from argument or stdin",
		Example: `  wpf db query "SELECT option_name, option_value FROM wp_options LIMIT 5"
  wpf db query --write "UPDATE wp_options SET option_value='Hi' WHERE option_name='blogname'"`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 0 {
				return errs.New(errs.InvalidInput, "--limit must be >= 0 (0 = unlimited)")
			}
			a, err := e.app()
			if err != nil {
				return err
			}
			sql := ""
			if len(args) == 1 && args[0] != "-" {
				sql = args[0]
			} else {
				if len(args) == 0 && privileged.IsTerminal(os.Stdin) {
					return errs.New(errs.Usage, "no SQL given").WithHint("pass a SQL query argument or pipe via stdin")
				}
				b, err := io.ReadAll(os.Stdin)
				if err != nil {
					return errs.Wrap(err, errs.Internal, "read stdin")
				}
				sql = string(b)
			}
			if strings.TrimSpace(sql) == "" {
				return errs.New(errs.Usage, "no SQL given").WithHint("pass a SQL query argument or pipe via stdin")
			}
			res, err := a.Query(cmd.Context(), e.site, sql, !write, limit)
			if err != nil {
				return err
			}
			return e.out.Result(res, func(w io.Writer) { renderRows(w, res) })
		},
	}
	cmd.Flags().BoolVar(&write, "write", false, "allow statements that modify data")
	cmd.Flags().IntVar(&limit, "limit", 1000, "maximum rows to return (0 = unlimited)")
	return cmd
}

func dbTablesCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "tables",
		Short: "List tables with approximate row counts and sizes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			res, err := a.Tables(cmd.Context(), e.site)
			if err != nil {
				return err
			}
			return e.out.Result(res, func(w io.Writer) { renderRows(w, res) })
		},
	}
}

func dbSchemaCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "schema <table>",
		Short: "Show a table's columns",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			res, err := a.Schema(cmd.Context(), e.site, args[0])
			if err != nil {
				return err
			}
			return e.out.Result(res, func(w io.Writer) { renderRows(w, res) })
		},
	}
}

func dbExportCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "export [file]",
		Short: "Dump the database (.sql or .sql.gz; - for stdout; default app/sql/<name>-<time>.sql)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			file := ""
			if len(args) == 1 {
				file = args[0]
			}
			if file == "-" && e.json {
				return errs.New(errs.Usage, "cannot export SQL to stdout ('-') with --json").
					WithHint("omit --json to stream SQL, or pass an output file path")
			}
			res, err := a.ExportDB(cmd.Context(), e.site, file, e.out.Out)
			if err != nil {
				return err
			}
			if file == "-" {
				return nil
			}
			return e.out.Result(res, func(w io.Writer) {
				st := output.StyleFor(w)
				fmt.Fprintf(w, "%s exported %s %s\n", st.OK(), st.Bold(res.File), st.Dim(fmt.Sprintf("(%.1f MB)", float64(res.Bytes)/1e6)))
			})
		},
	}
}

func dbImportCmd(e *env) *cobra.Command {
	var noRewrite bool
	cmd := &cobra.Command{
		Use:   "import <file>",
		Short: "Import a .sql or .sql.gz dump (- for stdin) and rewrite its URLs to this site",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			res, err := a.ImportDB(cmd.Context(), e.site, args[0], os.Stdin, !noRewrite)
			if err != nil {
				return err
			}
			renderWarnings(e.out, res.Warnings)
			return e.out.Result(res, func(w io.Writer) {
				st := output.StyleFor(w)
				fmt.Fprintf(w, "%s imported into %s\n", st.OK(), st.Bold(res.Site.Name))
			})
		},
	}
	cmd.Flags().BoolVar(&noRewrite, "no-rewrite", false, "don't replace the dump's site URL with this site's URL")
	return cmd
}

func dbSearchReplaceCmd(e *env) *cobra.Command {
	var dry bool
	cmd := &cobra.Command{
		Use:   "search-replace <search> <replace>",
		Short: "Replace text across all tables (safe for serialized data)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			res, err := a.SearchReplace(cmd.Context(), e.site, args[0], args[1], dry)
			if err != nil {
				return err
			}
			return e.out.Result(res, func(w io.Writer) {
				st := output.StyleFor(w)
				verb := "replaced"
				if dry {
					verb = "would replace"
				}
				fmt.Fprintf(w, "%s %s %d occurrence(s)\n", st.OK(), verb, res.Replacements)
			})
		},
	}
	cmd.Flags().BoolVar(&dry, "dry-run", false, "count matches without changing anything")
	return cmd
}

func dbShellCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:                "shell [mysql args...]",
		Short:              "Open the mysql client connected to the site database",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			args, err := splitSiteFlag(e, args)
			if err != nil {
				return err
			}
			if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
				return cmd.Help()
			}
			if e.json {
				return errs.New(errs.Usage, "db shell is interactive and cannot be used with --json").
					WithHint("use `wpf db query --json` instead")
			}
			a, err := e.app()
			if err != nil {
				return err
			}
			code, err := a.DBShell(cmd.Context(), e.site, args, stdio())
			if err != nil {
				return err
			}
			if code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
}

func dbInfoCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "info",
		Short: "Show database connection details",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			info, err := a.Info(cmd.Context(), e.site)
			if err != nil {
				return err
			}
			d := info.Database
			return e.out.Result(d, func(w io.Writer) {
				output.KV(w, [][2]string{
					{"Engine", d.Engine + " " + d.Version},
					{"Host", d.Host},
					{"Port", fmt.Sprint(d.Port)},
					{"Socket", d.Socket},
					{"Database", d.Name},
					{"User", d.User},
					{"Password", d.Password},
					{"URL", d.URL},
				})
			})
		},
	}
}
