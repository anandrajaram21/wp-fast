package app

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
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
	if err := os.MkdirAll(l.Run, 0o700); err != nil {
		return "", err
	}
	return p, fsutil.WriteFileAtomic(p, []byte(content), 0o600)
}

// Query runs SQL against a site's database.
func (a *App) Query(ctx context.Context, query, sql string, readOnly bool, limit int) (*db.Result, error) {
	if strings.TrimSpace(sql) == "" {
		return nil, errs.New(errs.Usage, "no SQL given").WithHint("pass a SQL query string")
	}
	if limit < 0 {
		return nil, errs.New(errs.InvalidInput, "limit must be >= 0 (0 = unlimited)")
	}
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if err := a.ensureRunning(ctx, s); err != nil {
		return nil, err
	}
	res, err := db.Query(ctx, db.ForSocket(a.Layout(s).MySQLSocket()), sql, readOnly, limit)
	if err != nil && readOnly && strings.Contains(err.Error(), "READ ONLY") {
		return nil, errs.As(err).WithHint("pass --write (CLI) or use db_execute (MCP) to modify data")
	}
	return res, err
}

// ExportResult describes a database export.
type ExportResult struct {
	File  string `json:"file"`
	Bytes int64  `json:"bytes"`
}

// ExportDB dumps the database to file ("" → app/sql/<name>-<timestamp>.sql; ".gz" compresses; "-" → w).
func (a *App) ExportDB(ctx context.Context, query, file string, w io.Writer) (*ExportResult, error) {
	if file == "-" && w == nil {
		return nil, errs.New(errs.InvalidInput, "stdout export ('-') is not supported here").
			WithHint("pass a file path or omit file to write to app/sql/")
	}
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
		file = filepath.Join(s.SQLDir(), fmt.Sprintf("%s-%s.sql", s.Name, time.Now().UTC().Format("20060102-150405")))
	}
	return a.dump(ctx, s, p, file, w)
}

func (a *App) dump(ctx context.Context, s *site.Site, p *prepared, file string, w io.Writer) (*ExportResult, error) {
	if file == "-" && w == nil {
		return nil, errs.New(errs.InvalidInput, "stdout export ('-') requires a writer")
	}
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
		final = a.expandPath(file)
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
		if ctx.Err() != nil {
			return nil, errs.Wrap(ctx.Err(), errs.Cancelled, "database export cancelled")
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, errs.Wrap(err, errs.ProcessFailed, "database export failed")
		}
		return nil, errs.Wrap(err, errs.ProcessFailed, "database export failed: %s", msg)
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
// came from another domain. When file is "-", SQL is read from stdin (must be non-nil).
func (a *App) ImportDB(ctx context.Context, query, file string, stdin io.Reader, rewriteURLs bool) (*Result, error) {
	if file == "" {
		return nil, errs.New(errs.Usage, "a SQL file path is required").WithHint("pass a .sql or .sql.gz file path")
	}
	if file == "-" && stdin == nil {
		return nil, errs.New(errs.InvalidInput, "stdin import ('-') is not supported here").
			WithHint("pass a path to a .sql or .sql.gz file")
	}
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
	if file != "-" {
		file = a.expandPath(file)
	}
	if err := a.importSQL(ctx, s, p, file, stdin); err != nil {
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

func (a *App) importSQL(ctx context.Context, s *site.Site, p *prepared, file string, stdin io.Reader) error {
	if file == "-" && stdin == nil {
		return errs.New(errs.InvalidInput, "stdin import ('-') requires an input stream")
	}
	cnf, err := a.clientCnf(s)
	if err != nil {
		return err
	}
	var in io.Reader
	if file == "-" {
		in = stdin
	} else {
		f, err := os.Open(file)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return errs.Wrap(err, errs.NotFound, "open %s", file)
			}
			return errs.Wrap(err, errs.InvalidInput, "open %s", file)
		}
		defer f.Close()
		in = f
		if strings.HasSuffix(file, ".gz") {
			gz, err := gzip.NewReader(f)
			if err != nil {
				return errs.Wrap(err, errs.InvalidInput, "read %s", file)
			}
			defer func() { _ = gz.Close() }()
			in = gz
		}
	}
	if s.Manifest.Database.Engine == site.EngineMariaDB {
		rw := newLineRewriter(in, func(line string) string { return mysql8Collation.ReplaceAllString(line, "utf8mb4_unicode_ci") })
		// Close and wait for the goroutine BEFORE f.Close() / gz.Close() run (LIFO defers).
		defer func() { _ = rw.Close() }()
		in = rw
	}
	cmd := exec.CommandContext(ctx, p.db.Client, "--defaults-file="+cnf, "--default-character-set=utf8mb4", db.Name)
	var stderr strings.Builder
	cmd.Stdin, cmd.Stderr = in, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return errs.Wrap(ctx.Err(), errs.Cancelled, "database import cancelled")
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return errs.Wrap(err, errs.ProcessFailed, "database import failed")
		}
		return errs.Wrap(err, errs.ProcessFailed, "database import failed: %s", msg)
	}
	return nil
}

type lineRewriter struct {
	pr   *io.PipeReader
	done chan struct{}
}

func newLineRewriter(r io.Reader, f func(string) string) *lineRewriter {
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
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
	return &lineRewriter{pr: pr, done: done}
}

func (l *lineRewriter) Read(p []byte) (int, error) { return l.pr.Read(p) }

func (l *lineRewriter) Close() error {
	err := l.pr.Close()
	<-l.done
	return err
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
	if search == "" {
		return nil, errs.New(errs.InvalidInput, "search string cannot be empty")
	}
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
	n, err := runSearchReplace(ctx, cli, s, search, replace, dryRun)
	if err != nil {
		return nil, err
	}
	return &SearchReplaceResult{Search: search, Replace: replace, Replacements: n, DryRun: dryRun}, nil
}

func runSearchReplace(ctx context.Context, cli wp.CLI, s *site.Site, search, replace string, dryRun bool) (int, error) {
	args := []string{"search-replace", "--all-tables-with-prefix", "--skip-columns=guid", "--format=count", "--skip-plugins", "--skip-themes"}
	if s.Manifest.Multisite != "" {
		args = append(args, "--network")
	}
	if dryRun {
		args = append(args, "--dry-run")
	}
	// Place flags before "--" so values starting with "-" are never parsed as options.
	args = append(args, "--", search, replace)
	out, err := cli.Run(ctx, args...)
	if err != nil {
		return 0, err
	}
	return parseTrailingInt(out), nil
}

// parseTrailingInt parses the last non-empty line as an integer (ignoring leading PHP notices).
func parseTrailingInt(s string) int {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if n, err := strconv.Atoi(strings.TrimSpace(lines[i])); err == nil {
			return n
		}
	}
	return 0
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
		n, err := runSearchReplace(ctx, cli, s, p[0], p[1], false)
		if err != nil {
			return total, err
		}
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
		return 1, errs.Wrap(err, errs.ProcessFailed, "run %s client", p.db.Engine)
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
	if strings.TrimSpace(table) == "" {
		return nil, errs.New(errs.InvalidInput, "table name is required").WithHint("list tables with `wpf db tables`")
	}
	return a.Query(ctx, query, "SHOW FULL COLUMNS FROM "+db.QuoteIdent(table), true, 0)
}
