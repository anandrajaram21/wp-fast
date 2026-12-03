// Package db talks to a site's database server over its unix socket.
package db

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

// Credentials used for every site database. Local development only; they match common
// local-WordPress conventions so imported sites and external tools work without setup.
const (
	User     = "root"
	Password = "root"
	Name     = "local"
)

// Conn identifies a database server.
type Conn struct {
	Socket   string
	User     string
	Password string
	Database string
}

// ForSocket returns the standard site connection on socket.
func ForSocket(socket string) Conn {
	return Conn{Socket: socket, User: User, Password: Password, Database: Name}
}

// Open opens a connection pool that accepts multiple statements per query (used for
// explicit writes and setup). Read-only access goes through openSingle.
func Open(c Conn) (*sql.DB, error) { return open(c, true) }

func open(c Conn, multi bool) (*sql.DB, error) {
	cfg := mysql.NewConfig()
	cfg.User = c.User
	cfg.Passwd = c.Password
	cfg.Net = "unix"
	cfg.Addr = c.Socket
	cfg.DBName = c.Database
	cfg.Timeout = 5 * time.Second
	cfg.ReadTimeout = 5 * time.Minute
	cfg.WriteTimeout = 5 * time.Minute
	cfg.MultiStatements = multi
	cfg.InterpolateParams = true
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(4)
	db.SetConnMaxLifetime(time.Minute)
	return db, nil
}

// Ping checks that the server accepts connections with the given credentials.
func Ping(ctx context.Context, c Conn) error {
	d, err := Open(c)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.PingContext(ctx)
}

// Exec runs statements in order.
func Exec(ctx context.Context, c Conn, stmts ...string) error {
	d, err := Open(c)
	if err != nil {
		return err
	}
	defer d.Close()
	for _, s := range stmts {
		if _, err := d.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	return nil
}

// Result is the outcome of a query: rows for statements that return them, counts otherwise.
type Result struct {
	Columns      []string         `json:"columns,omitempty"`
	Rows         []map[string]any `json:"rows,omitempty"`
	RowCount     int              `json:"row_count"`
	Truncated    bool             `json:"truncated,omitempty"`
	RowsAffected int64            `json:"rows_affected,omitempty"`
	LastInsertID int64            `json:"last_insert_id,omitempty"`
}

// Query runs one SQL statement. With readOnly, it executes inside a READ ONLY transaction that
// is always rolled back, so writes are rejected by the server. At most limit rows are returned.
func Query(ctx context.Context, c Conn, query string, readOnly bool, limit int) (*Result, error) {
	if readOnly {
		return queryReadOnly(ctx, c, query, limit)
	}
	d, err := Open(c)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	conn, err := d.Conn(ctx)
	if err != nil {
		return nil, errs.Wrap(err, errs.NotRunning, "connect to database").WithHint("is the site running? try `wpf start`")
	}
	defer conn.Close()

	if returnsRows(query) {
		rows, err := conn.QueryContext(ctx, query)
		if err != nil {
			return nil, errs.Wrap(err, errs.InvalidInput, "query failed")
		}
		return collect(rows, limit)
	}
	res, err := conn.ExecContext(ctx, query)
	if err != nil {
		return nil, errs.Wrap(err, errs.InvalidInput, "statement failed")
	}
	out := &Result{}
	out.RowsAffected, _ = res.RowsAffected()
	out.LastInsertID, _ = res.LastInsertId()
	return out, nil
}

// queryReadOnly runs a single read statement with three independent guards: the statement
// must be a read (SELECT/SHOW/...), multi-statement queries are disabled at the protocol
// level, and the session is READ ONLY so even an implicit commit cannot enable writes.
func queryReadOnly(ctx context.Context, c Conn, query string, limit int) (*Result, error) {
	if hasExecutableComment(query) {
		return nil, errs.New(errs.InvalidInput, "executable comments (/*! ... */ and /*M! ... */) are not allowed in read-only mode").WithHint("remove the comment, or use --write (CLI) or db_execute (MCP) if the statement is meant to change the server")
	}
	if !returnsRows(query) {
		return nil, errs.New(errs.InvalidInput, "only read statements (SELECT, SHOW, DESCRIBE, EXPLAIN, WITH) are allowed in read-only mode").WithHint("use --write (CLI) or db_execute (MCP) to modify data")
	}
	d, err := open(c, false)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	conn, err := d.Conn(ctx)
	if err != nil {
		return nil, errs.Wrap(err, errs.NotRunning, "connect to database").WithHint("is the site running? try `wpf start`")
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "SET SESSION TRANSACTION READ ONLY"); err != nil {
		return nil, err
	}
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // read-only transaction is always discarded
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, errs.Wrap(err, errs.InvalidInput, "query failed")
	}
	return collect(rows, limit)
}

// hasExecutableComment reports whether q contains a MySQL "/*!" or MariaDB "/*M!" comment.
// The server runs their contents, so the leading-keyword check in returnsRows cannot see
// what they do (e.g. "/*!SET @@GLOBAL.general_log_file = */ (SELECT ...)" changes server
// settings, which a READ ONLY transaction does not prevent). Matches inside string
// literals are rejected too; that false positive is the safe direction.
func hasExecutableComment(q string) bool {
	for i := strings.Index(q, "/*"); i >= 0; i = strings.Index(q, "/*") {
		q = q[i+2:]
		if strings.HasPrefix(q, "!") || strings.HasPrefix(q, "M!") || strings.HasPrefix(q, "m!") {
			return true
		}
	}
	return false
}

func returnsRows(q string) bool {
	q = stripLeadingSQLComments(q)
	q = strings.TrimLeft(q, "(\t\r\n ")
	if q == "" {
		return false
	}
	end := 0
	for end < len(q) && ((q[end] >= 'a' && q[end] <= 'z') || (q[end] >= 'A' && q[end] <= 'Z') || q[end] == '_') {
		end++
	}
	switch strings.ToUpper(q[:end]) {
	case "SELECT", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "WITH", "VALUES", "TABLE":
		return true
	default:
		return false
	}
}

func stripLeadingSQLComments(s string) string {
	for {
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(s, "--"):
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
			} else {
				return ""
			}
		case strings.HasPrefix(s, "#"):
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
			} else {
				return ""
			}
		case strings.HasPrefix(s, "/*"):
			if i := strings.Index(s[2:], "*/"); i >= 0 {
				s = s[2+i+2:]
			} else {
				return ""
			}
		default:
			return s
		}
	}
}

func collect(rows *sql.Rows, limit int) (*Result, error) {
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := &Result{Columns: cols, Rows: []map[string]any{}}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if limit > 0 && out.RowCount >= limit {
			out.Truncated = true
			break
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(cols))
		for i, c := range cols {
			row[c] = convert(vals[i])
		}
		out.Rows = append(out.Rows, row)
		out.RowCount++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Drain any subsequent result sets (for multi-statement write queries) so server
	// errors in trailing statements are never silently swallowed.
	for rows.NextResultSet() {
		for rows.Next() {
		}
	}
	return out, rows.Err()
}

func convert(v any) any {
	switch x := v.(type) {
	case []byte:
		if utf8.Valid(x) {
			return string(x)
		}
		return "base64:" + base64.StdEncoding.EncodeToString(x)
	case time.Time:
		return x.Format(time.RFC3339)
	default:
		return x
	}
}

// QuoteIdent quotes a MySQL identifier.
func QuoteIdent(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
