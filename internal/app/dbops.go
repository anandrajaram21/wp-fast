package app

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/db"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/wp"
)

// clientCnf writes a [client] options file so credentials never appear on command lines.
func (a *App) clientCnf(s *site.Site) (string, error) {
	l := a.Layout(s)
	p := filepath.Join(l.Run, "client.cnf")
	content := fmt.Sprintf("[client]\nuser=%s\npassword=%s\nsocket=%s\n", db.User, db.Password, l.MySQLSocket())
	if err := os.MkdirAll(l.Run, 0o755); err != nil {
		return "", err
	}
	return p, fsutil.WriteFileAtomic(p, []byte(content), 0o600)
}

// Query runs SQL against a site's database.
func (a *App) Query(ctx context.Context, query, sql string, readOnly bool, limit int) (*db.Result, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if err := a.ensureRunning(ctx, s); err != nil {
		return nil, err
	}
	return db.Query(ctx, db.ForSocket(a.Layout(s).MySQLSocket()), sql, readOnly, limit)
}

// ExportResult describes a database export.
type ExportResult struct {
	File  string `json:"file"`
	Bytes int64  `json:"bytes"`
}

// ExportDB dumps the database to file ("" → app/sql/<name>-<timestamp>.sql; ".gz" compresses; "-" → w).
func (a *App) ExportDB(ctx context.Context, query, file string, w io.Writer) (*ExportResult, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if err := a.ensureRunning(ctx, s); err != nil {
		return nil, err
	}
	p, err := a.prepare(ctx, s.Manifest)
	if err != nil {
		return nil, err
	}
	if file == "" {
		file = filepath.Join(s.SQLDir(), fmt.Sprintf("%s-%s.sql", s.Name, time.Now().Format("20060102-150405")))
	}
	return a.dump(ctx, s, p, file, w)
}

func (a *App) dump(ctx context.Context, s *site.Site, p *prepared, file string, w io.Writer) (*ExportResult, error) {
	cnf, err := a.clientCnf(s)
	if err != nil {
		return nil, err
	}
	args := []string{"--defaults-file=" + cnf, "--single-transaction", "--quick", "--routines", "--triggers", "--no-tablespaces", "--default-character-set=utf8mb4"}
	if s.Manifest.Database.Engine == site.EngineMySQL {
		args = append(args, "--set-gtid-purged=OFF", "--column-statistics=0")
	}
	args = append(args, db.Name)

	out := w
	var f *os.File
	final := file
	if file != "-" {
		if !filepath.IsAbs(file) {
			final = filepath.Join(a.Cwd, file)
		}
		if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
			return nil, err
		}
		// Write next to the target and rename on success, so a failed dump never clobbers
		// an existing file.
		if f, err = os.CreateTemp(filepath.Dir(final), "."+filepath.Base(final)+".tmp-*"); err != nil {
			return nil, err
		}
		defer os.Remove(f.Name())
		defer f.Close()
		out = f
	}
	counter := &countingWriter{w: out}
	var gz *gzip.Writer
	dest := io.Writer(counter)
	if strings.HasSuffix(file, ".gz") {
		gz = gzip.NewWriter(counter)
		dest = gz
	}
	cmd := exec.CommandContext(ctx, p.db.Dump, args...)
	var stderr strings.Builder
	cmd.Stdout, cmd.Stderr = dest, &stderr
	if err := cmd.Run(); err != nil {
		return nil, errs.New(errs.ProcessFailed, "database export failed: %s", strings.TrimSpace(stderr.String()))
	}
	if gz != nil {
		if err := gz.Close(); err != nil {
			return nil, err
		}
	}
	if f != nil {
		if err := f.Close(); err != nil {
			return nil, err
		}
		if err := os.Rename(f.Name(), final); err != nil {
			return nil, err
		}
	}
	return &ExportResult{File: final, Bytes: counter.n}, nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.n += int64(n)
	return n, err
}

// ImportDB loads a .sql or .sql.gz dump into the site database, then rewrites URLs if the dump
// came from another domain.
func (a *App) ImportDB(ctx context.Context, query, file string, rewriteURLs bool) (*Result, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if err := a.ensureRunning(ctx, s); err != nil {
		return nil, err
	}
	p, err := a.prepare(ctx, s.Manifest)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(file) && file != "-" {
		file = filepath.Join(a.Cwd, file)
	}
	if err := a.importSQL(ctx, s, p, file); err != nil {
		return nil, err
	}
	res := &Result{}
	if rewriteURLs {
		cli, err := a.wpCLI(ctx, s, p)
		if err != nil {
			return nil, err
		}
		if w := a.rewriteURLsAfterImport(ctx, s, cli); w != "" {
			res.Warnings = append(res.Warnings, w)
		}
	}
	res.Site = a.info(ctx, s)
	return res, nil
}

// mysql8Collations are not understood by MariaDB; rewritten on import when targeting MariaDB.
var mysql8Collation = regexp.MustCompile(`utf8mb4_0900_[a-z_]+`)

func (a *App) importSQL(ctx context.Context, s *site.Site, p *prepared, file string) error {
	cnf, err := a.clientCnf(s)
	if err != nil {
		return err
	}
	var in io.Reader
	if file == "-" {
		in = os.Stdin
	} else {
		f, err := os.Open(file)
		if err != nil {
			return errs.Wrap(err, errs.NotFound, "open %s", file)
		}
		defer f.Close()
		in = f
		if strings.HasSuffix(file, ".gz") {
			gz, err := gzip.NewReader(f)
			if err != nil {
				return errs.Wrap(err, errs.InvalidInput, "read %s", file)
			}
			defer gz.Close()
			in = gz
		}
	}
	if s.Manifest.Database.Engine == site.EngineMariaDB {
		in = rewriteLines(in, func(line string) string { return mysql8Collation.ReplaceAllString(line, "utf8mb4_unicode_ci") })
	}
	cmd := exec.CommandContext(ctx, p.db.Client, "--defaults-file="+cnf, "--default-character-set=utf8mb4", db.Name)
	var stderr strings.Builder
	cmd.Stdin, cmd.Stderr = in, &stderr
	if err := cmd.Run(); err != nil {
		return errs.New(errs.ProcessFailed, "database import failed: %s", strings.TrimSpace(stderr.String()))
	}
	return nil
}

func rewriteLines(r io.Reader, f func(string) string) io.Reader {
	pr, pw := io.Pipe()
	go func() {
		br := bufio.NewReaderSize(r, 1<<20)
		bw := bufio.NewWriterSize(pw, 1<<20)
		for {
			line, err := br.ReadString('\n')
			if line != "" {
				if _, werr := bw.WriteString(f(line)); werr != nil {
					pw.CloseWithError(werr)
					return
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		pw.CloseWithError(bw.Flush())
	}()
	return pr
}

// rewriteURLsAfterImport replaces the imported site's URL with this site's URL. Returns a warning on failure.
func (a *App) rewriteURLsAfterImport(ctx context.Context, s *site.Site, cli wp.CLI) string {
	cli.URL = "" // the imported home URL is unknown; don't let WP-CLI pick a blog by URL
	old, err := cli.Run(ctx, "option", "get", "siteurl", "--skip-plugins", "--skip-themes")
	if err != nil {
		return "could not read siteurl after import: " + err.Error()
	}
	old = strings.TrimRight(strings.TrimSpace(old), "/")
	newURL := a.URLs.Home(s)
	if old == "" || old == newURL {
		return ""
	}
	a.Logf("replacing %s with %s", old, newURL)
	if _, err := a.searchReplace(ctx, cli, s, old, newURL); err != nil {
		return "URL rewrite failed: " + err.Error()
	}
	return ""
}

// SearchReplaceResult reports a search-replace.
type SearchReplaceResult struct {
	Search       string `json:"search"`
	Replace      string `json:"replace"`
	Replacements int    `json:"replacements"`
	DryRun       bool   `json:"dry_run"`
}

// SearchReplace runs a serialization-safe search/replace across all tables.
func (a *App) SearchReplace(ctx context.Context, query, search, replace string, dryRun bool) (*SearchReplaceResult, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if err := a.ensureRunning(ctx, s); err != nil {
		return nil, err
	}
	cli, err := a.wpCLI(ctx, s, nil)
	if err != nil {
		return nil, err
	}
	args := []string{"search-replace", search, replace, "--all-tables-with-prefix", "--skip-columns=guid", "--format=count", "--skip-plugins", "--skip-themes"}
	if s.Manifest.Multisite != "" {
		args = append(args, "--network")
	}
	if dryRun {
		args = append(args, "--dry-run")
	}
	out, err := cli.Run(ctx, args...)
	if err != nil {
		return nil, err
	}
	n := 0
	fmt.Sscanf(strings.TrimSpace(out), "%d", &n) //nolint:errcheck // count defaults to 0
	return &SearchReplaceResult{Search: search, Replace: replace, Replacements: n, DryRun: dryRun}, nil
}

// searchReplace replaces a URL and its protocol-relative / escaped variants.
func (a *App) searchReplace(ctx context.Context, cli wp.CLI, s *site.Site, from, to string) (int, error) {
	total := 0
	pairs := [][2]string{{from, to}}
	if strings.Contains(from, "://") && strings.Contains(to, "://") {
		fromHost, toHost := strings.SplitN(from, "://", 2)[1], strings.SplitN(to, "://", 2)[1]
		pairs = append(pairs,
			[2]string{strings.ReplaceAll(from, "/", `\/`), strings.ReplaceAll(to, "/", `\/`)}, // JSON-escaped (block attrs)
			[2]string{"//" + fromHost, "//" + toHost},                                         // protocol-relative & other scheme
		)
	}
	for _, p := range pairs {
		args := []string{"search-replace", p[0], p[1], "--all-tables-with-prefix", "--skip-columns=guid", "--format=count", "--skip-plugins", "--skip-themes"}
		if s.Manifest.Multisite != "" {
			args = append(args, "--network")
		}
		out, err := cli.Run(ctx, args...)
		if err != nil {
			return total, err
		}
		n := 0
		fmt.Sscanf(strings.TrimSpace(out), "%d", &n) //nolint:errcheck
		total += n
	}
	return total, nil
}

// DBShell opens an interactive mysql client for the site.
func (a *App) DBShell(ctx context.Context, query string, args []string, stdio IO) (int, error) {
	s, err := a.Site(query)
	if err != nil {
		return 1, err
	}
	if err := a.ensureRunning(ctx, s); err != nil {
		return 1, err
	}
	p, err := a.prepare(ctx, s.Manifest)
	if err != nil {
		return 1, err
	}
	cnf, err := a.clientCnf(s)
	if err != nil {
		return 1, err
	}
	cmd := exec.CommandContext(ctx, p.db.Client, append([]string{"--defaults-file=" + cnf, db.Name}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdio.In, stdio.Out, stdio.Err
	if err := cmd.Run(); err != nil {
		if cmd.ProcessState != nil {
			return cmd.ProcessState.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}

// Tables lists tables with row counts and sizes.
func (a *App) Tables(ctx context.Context, query string) (*db.Result, error) {
	return a.Query(ctx, query, `SELECT TABLE_NAME AS name, TABLE_ROWS AS approx_rows, ROUND((DATA_LENGTH + INDEX_LENGTH)/1024) AS size_kb
FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() ORDER BY TABLE_NAME`, true, 0)
}

// Schema describes a table's columns.
func (a *App) Schema(ctx context.Context, query, table string) (*db.Result, error) {
	return a.Query(ctx, query, "SHOW FULL COLUMNS FROM "+db.QuoteIdent(table), true, 0)
}
