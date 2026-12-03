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
	s := StyleFor(p.Err)
	msg := fmt.Sprintf(format, args...)
	if s.Color {
		fmt.Fprintf(p.Err, "%s %s\n", s.Cyan("▸"), s.Dim(msg))
		return
	}
	fmt.Fprintf(p.Err, "• %s\n", msg)
}

// Warn writes a warning to stderr (always shown).
func (p *Printer) Warn(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := StyleFor(p.Err)
	msg := fmt.Sprintf(format, args...)
	if s.Color {
		fmt.Fprintf(p.Err, "%s %s\n", s.BoldYellow("⚠ warning:"), msg)
		return
	}
	fmt.Fprintf(p.Err, "warning: %s\n", msg)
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
	s := StyleFor(p.Err)
	if s.Color {
		fmt.Fprintf(p.Err, "%s %s\n", s.BoldRed("✗ error:"), e.Message)
		if e.Hint != "" {
			fmt.Fprintf(p.Err, "  %s %s\n", s.Cyan("→ hint:"), e.Hint)
		}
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

// Table renders rows with ANSI-aware aligned columns.
func Table(w io.Writer, header []string, rows [][]string) {
	s := StyleFor(w)
	cols := len(header)
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return
	}
	widths := make([]int, cols)
	for i, h := range header {
		widths[i] = visibleWidth(h)
	}
	for _, r := range rows {
		for i, c := range r {
			if cw := visibleWidth(c); cw > widths[i] {
				widths[i] = cw
			}
		}
	}

	writeRow := func(cells []string, styleHeader bool) {
		var b strings.Builder
		for i := 0; i < cols; i++ {
			cell := ""
			if i < len(cells) {
				cell = cells[i]
			}
			styled := cell
			if styleHeader {
				styled = s.Bold(cell)
			}
			if i < cols-1 {
				b.WriteString(padRight(styled, widths[i]))
				b.WriteString("  ")
			} else {
				b.WriteString(styled)
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}

	if len(header) > 0 {
		writeRow(header, true)
		if s.Color {
			var sep strings.Builder
			for i := 0; i < cols; i++ {
				if i > 0 {
					sep.WriteString("  ")
				}
				sep.WriteString(s.Rule(widths[i]))
			}
			fmt.Fprintln(w, sep.String())
		}
	}
	for _, r := range rows {
		writeRow(r, false)
	}
}

// KV renders aligned key/value pairs with ANSI-aware column widths.
func KV(w io.Writer, pairs [][2]string) {
	s := StyleFor(w)
	width := 0
	for _, kv := range pairs {
		if kv[1] == "" {
			continue
		}
		if kw := visibleWidth(kv[0]); kw > width {
			width = kw
		}
	}
	for _, kv := range pairs {
		if kv[1] == "" {
			continue
		}
		if s.Color {
			label := padRight(s.Dim(kv[0]), width)
			fmt.Fprintf(w, "%s  %s\n", label, kv[1])
		} else {
			label := padRight(kv[0]+":", width+1)
			fmt.Fprintf(w, "%s  %s\n", label, kv[1])
		}
	}
}
