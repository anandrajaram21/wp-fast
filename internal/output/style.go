package output

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/anandrajaram21/wp-fast/internal/privileged"
)

// ColorEnabled reports whether ANSI styling should be written to w.
// Honors NO_COLOR, CLICOLOR, CLICOLOR_FORCE, FORCE_COLOR, and TERM=dumb.
func ColorEnabled(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("CLICOLOR") == "0" || strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	if v := os.Getenv("CLICOLOR_FORCE"); v != "" && v != "0" {
		return true
	}
	if v := os.Getenv("FORCE_COLOR"); v != "" && v != "0" {
		return true
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	return privileged.IsTerminal(f)
}

// Style formats terminal text with ANSI SGR sequences when Color is true,
// and returns clean plain text otherwise.
type Style struct {
	Color bool
}

// StyleFor returns a Style configured for w.
func StyleFor(w io.Writer) Style {
	return Style{Color: ColorEnabled(w)}
}

func (s Style) wrap(code, text string) string {
	if !s.Color || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (s Style) Bold(t string) string       { return s.wrap("1", t) }
func (s Style) Dim(t string) string        { return s.wrap("2", t) }
func (s Style) Red(t string) string        { return s.wrap("31", t) }
func (s Style) Green(t string) string      { return s.wrap("32", t) }
func (s Style) Yellow(t string) string     { return s.wrap("33", t) }
func (s Style) Cyan(t string) string       { return s.wrap("36", t) }
func (s Style) BoldRed(t string) string    { return s.wrap("1;31", t) }
func (s Style) BoldGreen(t string) string  { return s.wrap("1;32", t) }
func (s Style) BoldYellow(t string) string { return s.wrap("1;33", t) }
func (s Style) BoldCyan(t string) string   { return s.wrap("1;36", t) }

// URL highlights a link.
func (s Style) URL(u string) string { return s.Cyan(u) }

// Code highlights an inline command or flag snippet.
func (s Style) Code(c string) string {
	if !s.Color {
		return "`" + c + "`"
	}
	return s.Cyan(c)
}

// OK returns a success checkmark.
func (s Style) OK() string { return s.BoldGreen("✓") }

// Fail returns a failure cross.
func (s Style) Fail() string { return s.BoldRed("✗") }

// Status renders a site/service status with a colored dot when styled,
// or the raw status string in plain mode so scripts can parse it easily.
func (s Style) Status(state string) string {
	if !s.Color {
		return state
	}
	switch strings.ToLower(state) {
	case "running", "ready", "ok":
		return s.Green("● " + state)
	case "starting":
		return s.Yellow("◐ " + state)
	case "stopped", "disabled":
		return s.Dim("○ " + state)
	case "failed", "error":
		return s.BoldRed("✗ " + state)
	case "missing":
		return s.Yellow("! " + state)
	default:
		return state
	}
}

// Rule prints a subtle horizontal divider when styled.
func (s Style) Rule(n int) string {
	if n < 1 {
		return ""
	}
	return s.Dim(strings.Repeat("─", n))
}

// Header prints a styled section/card heading with an underline rule on TTYs,
// or a clean plain heading when not styled.
func Header(w io.Writer, title, badge string) {
	s := StyleFor(w)
	line := s.Bold(title)
	vis := visibleWidth(title)
	if badge != "" {
		line += "  " + badge
		vis += 2 + visibleWidth(badge)
	}
	fmt.Fprintln(w, line)
	if s.Color {
		width := vis
		if width < 32 {
			width = 32
		}
		if width > 64 {
			width = 64
		}
		fmt.Fprintln(w, s.Rule(width))
	}
}

// visibleWidth returns the printable rune width of str, ignoring ANSI CSI escape sequences.
func visibleWidth(str string) int {
	n := 0
	for i := 0; i < len(str); {
		if str[i] == 0x1b && i+1 < len(str) && str[i+1] == '[' {
			j := i + 2
			for j < len(str) && (str[j] < 0x40 || str[j] > 0x7e) {
				j++
			}
			if j < len(str) {
				j++
			}
			i = j
			continue
		}
		_, size := utf8.DecodeRuneInString(str[i:])
		n++
		i += size
	}
	return n
}

func padRight(str string, width int) string {
	pad := width - visibleWidth(str)
	if pad <= 0 {
		return str
	}
	return str + strings.Repeat(" ", pad)
}
