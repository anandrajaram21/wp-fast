// Package hosts manages a clearly delimited block of entries in /etc/hosts so that site
// domains (mysite.local) resolve to loopback. Everything outside the block is preserved
// byte-for-byte.
package hosts

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/privileged"
	"github.com/anandrajaram21/wp-fast/internal/tld"
)

// Block markers.
const (
	Begin = "# >>> wpf managed hosts (do not edit this block) >>>"
	End   = "# <<< wpf managed hosts <<<"
)

// DefaultFile is the system hosts file.
const DefaultFile = "/etc/hosts"

// DefaultHelperPath is where `wpf setup` installs the root-owned helper. On macOS it lives in
// the root-owned /Library/PrivilegedHelperTools; /usr/local is often user-writable there.
var DefaultHelperPath = func() string {
	if runtime.GOOS == "darwin" {
		return "/Library/PrivilegedHelperTools/wpf-helper"
	}
	return "/usr/local/libexec/wpf-helper"
}()

// ValidHostname reports whether h is a strictly valid lowercase hostname with at least one dot.
//
// Only hostnames under a reserved local TLD (see package tld) are valid, so the privileged
// helper can never be used to redirect real internet domains.
func ValidHostname(h string) bool {
	if len(h) == 0 || len(h) > 253 || !strings.Contains(h, ".") || !tld.IsLocal(h) {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

// locate returns the byte range [start, end) of the managed block, including the end
// marker's trailing newline. ok is false when no block exists.
func locate(current []byte) (start, end int, ok bool, err error) {
	start = lineIndex(current, Begin, 0)
	if start < 0 {
		if lineIndex(current, End, 0) >= 0 {
			return 0, 0, false, fmt.Errorf("hosts file has a %q marker without %q", End, Begin)
		}
		return 0, 0, false, nil
	}
	if prevEnd := lineIndex(current, End, 0); prevEnd >= 0 && prevEnd < start {
		return 0, 0, false, fmt.Errorf("hosts file has a %q marker before %q", End, Begin)
	}
	e := lineIndex(current, End, start+len(Begin))
	if e < 0 {
		return 0, 0, false, fmt.Errorf("hosts file has a %q marker without %q", Begin, End)
	}
	end = e + len(End)
	if end < len(current) && current[end] == '\r' {
		end++
	}
	if end < len(current) && current[end] == '\n' {
		end++
	}
	if lineIndex(current, Begin, start+len(Begin)) >= 0 || lineIndex(current, End, end) >= 0 {
		return 0, 0, false, fmt.Errorf("hosts file has duplicate wpf managed block markers")
	}
	return start, end, true, nil
}

// lineIndex finds marker as a whole line (ignoring trailing whitespace) at or after from.
func lineIndex(b []byte, marker string, from int) int {
	for i := from; i < len(b); {
		j := bytes.IndexByte(b[i:], '\n')
		line := b[i:]
		next := len(b)
		if j >= 0 {
			line = b[i : i+j]
			next = i + j + 1
		}
		if string(bytes.TrimRight(line, " \t\r")) == marker {
			return i
		}
		i = next
	}
	return -1
}

// Render returns current with the managed block set to hostnames. An empty list removes
// the block. Hostnames are deduplicated and sorted; invalid names are rejected.
func Render(current []byte, hostnames []string) ([]byte, error) {
	names, err := normalize(hostnames)
	if err != nil {
		return nil, err
	}
	start, end, ok, err := locate(current)
	if err != nil {
		return nil, err
	}
	var block bytes.Buffer
	if len(names) > 0 {
		block.WriteString(Begin + "\n")
		for _, h := range names {
			fmt.Fprintf(&block, "127.0.0.1 %s\n::1 %s\n", h, h)
		}
		block.WriteString(End + "\n")
	}
	var out bytes.Buffer
	if ok {
		out.Write(current[:start])
		out.Write(block.Bytes())
		out.Write(current[end:])
		return out.Bytes(), nil
	}
	out.Write(current)
	if block.Len() > 0 {
		if len(current) > 0 && current[len(current)-1] != '\n' {
			out.WriteByte('\n')
		}
		out.Write(block.Bytes())
	}
	return out.Bytes(), nil
}

func normalize(hostnames []string) ([]string, error) {
	seen := make(map[string]bool, len(hostnames))
	out := make([]string, 0, len(hostnames))
	for _, h := range hostnames {
		if !ValidHostname(h) {
			return nil, errs.New(errs.InvalidInput, "invalid hostname %q", h)
		}
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Managed returns the sorted hostnames currently present in the managed block.
func Managed(current []byte) []string {
	start, end, ok, err := locate(current)
	if !ok || err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(string(current[start:end]), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		for _, h := range f[1:] {
			if !seen[h] {
				seen[h] = true
				out = append(out, h)
			}
		}
	}
	sort.Strings(out)
	return out
}

// Manager keeps the managed block in sync with the desired hostnames.
type Manager struct {
	File        string // default /etc/hosts
	HelperPath  string // default /usr/local/libexec/wpf-helper
	Interactive bool   // allow an interactive sudo password prompt as a last resort
	Runner      privileged.Runner
	// DirectOnly never uses the privileged helper (which always edits /etc/hosts); File must be writable.
	DirectOnly bool
}

// FileEnv names an environment variable that points wpf at another hosts file. Isolated test
// homes (WPF_HOME=/tmp/...) use it so they never rewrite the real /etc/hosts block.
const FileEnv = "WPF_HOSTS_FILE"

// FromEnv returns a Manager for the hosts file selected by WPF_HOSTS_FILE, or /etc/hosts.
func FromEnv(interactive bool) *Manager {
	if f := os.Getenv(FileEnv); f != "" {
		return &Manager{File: f, DirectOnly: true}
	}
	return &Manager{File: DefaultFile, HelperPath: DefaultHelperPath, Interactive: interactive}
}

func (m *Manager) file() string {
	if m.File != "" {
		return m.File
	}
	return DefaultFile
}

func (m *Manager) helper() string {
	if m.HelperPath != "" {
		return m.HelperPath
	}
	return DefaultHelperPath
}

func (m *Manager) runner() privileged.Runner {
	if m.Runner != nil {
		return m.Runner
	}
	return privileged.Exec{}
}

// Sync writes the managed block so it contains exactly hostnames. It reports whether the
// file changed.
func (m *Manager) Sync(ctx context.Context, hostnames []string) (bool, error) {
	path := m.file()
	current, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	next, err := Render(current, hostnames)
	if err != nil {
		return false, err
	}
	if bytes.Equal(current, next) {
		return false, nil
	}
	if unix.Access(path, unix.W_OK) == nil {
		return true, writeDirect(path, next)
	}
	if m.DirectOnly {
		return false, errs.New(errs.SetupRequired, "%s is not writable", path).WithHint("unset %s or make the file writable", FileEnv)
	}
	if !fsutil.Exists(m.helper()) {
		return false, errs.New(errs.SetupRequired, "hosts file not updated").
			WithHint("run `wpf setup` once to allow wpf to manage %s", path)
	}
	names, _ := normalize(hostnames) // already validated by Render
	stdin := strings.NewReader(strings.Join(names, "\n") + "\n")
	el := privileged.Elevator{Runner: m.runner(), Interactive: m.Interactive}
	if err := el.Run(ctx, stdin, m.helper(), "hosts-sync"); err != nil {
		if errs.Is(err, errs.SetupRequired) {
			return false, errs.New(errs.SetupRequired, "hosts file not updated").
				WithHint("run `wpf setup` once to allow wpf to manage %s", path)
		}
		return false, err
	}
	return true, nil
}

// writeDirect writes a file we can write ourselves, atomically when the directory permits.
func writeDirect(path string, data []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if unix.Access(filepath.Dir(path), unix.W_OK) == nil {
		return fsutil.WriteFileAtomic(path, data, info.Mode().Perm())
	}
	return os.WriteFile(path, data, info.Mode().Perm()) //nolint:gosec // G703: path is controlled hosts file location
}

// Lookup reports whether host is present in the managed block.
func (m *Manager) Lookup(host string) bool {
	current, err := os.ReadFile(m.file())
	if err != nil {
		return false
	}
	for _, h := range Managed(current) {
		if h == host {
			return true
		}
	}
	return false
}
