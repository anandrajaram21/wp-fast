// Package output renders command results for humans (tables, short text) or agents (JSON).
//
// Contract: in JSON mode, stdout contains exactly one JSON document per command — the result
// or {"error": {...}}. Progress and logs always go to stderr.
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"text/tabwriter"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

// Logf reports progress. Implementations must be safe to call from multiple goroutines.
type Logf func(format string, args ...any)

// Discard is a Logf that drops everything.
func Discard(string, ...any) {}

// Printer writes results and diagnostics. Its methods are safe for concurrent use.
type Printer struct {
	JSON  bool
	Quiet bool
	Out   io.Writer
	Err   io.Writer

	mu sync.Mutex
}

// New returns a printer on stdout/stderr.
func New(jsonMode, quiet bool) *Printer {
	return &Printer{JSON: jsonMode, Quiet: quiet, Out: os.Stdout, Err: os.Stderr}
}

// Result prints v as JSON, or calls human to render it as text.
func (p *Printer) Result(v any, human func(w io.Writer)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.JSON {
		return WriteJSON(p.Out, v)
	}
	if human != nil {
		human(p.Out)
	}
	return nil
}

// Progress writes a progress line to stderr (suppressed by --quiet).
func (p *Printer) Progress(format string, args ...any) {
	if p.Quiet {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintf(p.Err, "• "+format+"\n", args...)
}

// Warn writes a warning to stderr (always shown).
func (p *Printer) Warn(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintf(p.Err, "warning: "+format+"\n", args...)
}

// Error renders an error.
func (p *Printer) Error(err error) {
	e := errs.As(err)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.JSON {
		_ = WriteJSON(p.Out, map[string]any{"error": e})
		return
	}
	fmt.Fprintf(p.Err, "error: %s\n", e.Message)
	if e.Hint != "" {
		fmt.Fprintf(p.Err, "hint:  %s\n", e.Hint)
	}
}

// WriteJSON writes v as indented JSON followed by a newline.
func WriteJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// Table renders rows with aligned columns.
func Table(w io.Writer, header []string, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	_ = tw.Flush()
}

// KV renders aligned key/value pairs.
func KV(w io.Writer, pairs [][2]string) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, kv := range pairs {
		if kv[1] == "" {
			continue
		}
		fmt.Fprintf(tw, "%s:\t%s\n", kv[0], kv[1])
	}
	_ = tw.Flush()
}
