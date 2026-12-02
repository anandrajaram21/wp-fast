// Package helper implements wpf-helper, a tiny root-owned copy of the wpf binary that `wpf setup`
// installs at InstallPath. A sudoers drop-in allows the installing user to run exactly
// `wpf-helper hosts-sync` without a password, so day-to-day site creation never prompts.
//
// The helper deliberately does one thing: rewrite the wpf-managed block of /etc/hosts with
// hostnames read from stdin, each strictly validated. It reads no environment variables and
// takes no paths from its input.
package helper

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"syscall"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/hosts"
)

// InstallPath is where the helper is installed (root-owned directory).
var InstallPath = hosts.DefaultHelperPath

const (
	// SudoersPath is the sudoers drop-in that allows `wpf-helper hosts-sync`.
	SudoersPath = "/etc/sudoers.d/wpf"
	// sudoersStaging is validated before being moved into place. sudo ignores files in
	// sudoers.d whose names contain a dot, so a half-written staging file is never active.
	sudoersStaging = "/etc/sudoers.d/.wpf-staging"
	maxInput       = 64 << 10
	cmdHostsSync   = "hosts-sync"
)

// testOverride is set only by tests to redirect the hosts file and skip DNS flushing.
var testOverride struct {
	hostsFile string
	noFlush   bool
}

func hostsFile() string {
	if testOverride.hostsFile != "" {
		return testOverride.hostsFile
	}
	return hosts.DefaultFile
}

// Main is the helper's entry point. It returns a process exit code.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != cmdHostsSync {
		_, _ = fmt.Fprintln(stderr, "usage: wpf-helper hosts-sync < hostnames")
		return 2
	}
	names, err := readHostnames(stdin)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "wpf-helper: %v\n", err)
		return 2
	}
	changed, err := syncHosts(hostsFile(), names)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "wpf-helper: %v\n", err)
		return 1
	}
	if changed && !testOverride.noFlush {
		flushDNS()
	}
	if changed {
		_, _ = fmt.Fprintln(stdout, "updated")
	} else {
		_, _ = fmt.Fprintln(stdout, "unchanged")
	}
	return 0
}

func readHostnames(r io.Reader) ([]string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	if err != nil {
		return nil, fmt.Errorf("read stdin: %w", err)
	}
	if len(data) > maxInput {
		return nil, fmt.Errorf("input exceeds %d bytes", maxInput)
	}
	var names []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := string(bytes.TrimSpace(sc.Bytes()))
		if line == "" {
			continue
		}
		if !hosts.ValidHostname(line) {
			return nil, fmt.Errorf("invalid hostname %q", line)
		}
		names = append(names, line)
	}
	return names, sc.Err()
}

// syncHosts atomically rewrites path, preserving its mode and ownership.
func syncHosts(path string, names []string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	next, err := hosts.Render(current, names)
	if err != nil {
		return false, err
	}
	if bytes.Equal(current, next) {
		return false, nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hosts.wpf-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // no-op after rename
	if _, err := tmp.Write(next); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
		if err := tmp.Chown(int(st.Uid), int(st.Gid)); err != nil {
			_ = tmp.Close()
			return false, err
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	return true, os.Rename(tmp.Name(), path)
}

var userRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)

// SudoersContent returns the sudoers drop-in allowing user to run only `wpf-helper hosts-sync`.
func SudoersContent(user string) (string, error) {
	if !userRe.MatchString(user) {
		return "", errs.New(errs.InvalidInput, "refusing to write sudoers rule for unusual user name %q", user)
	}
	return fmt.Sprintf("# Installed by `wpf setup`. Lets %s update wpf's block in /etc/hosts.\n%s ALL=(root) NOPASSWD: %s %s\n",
		user, user, InstallPath, cmdHostsSync), nil
}

func rootGroup() string {
	if runtime.GOOS == "darwin" {
		return "wheel"
	}
	return "root"
}

// Step is one root command, optionally fed stdin.
type Step struct {
	Args  []string
	Stdin string
}

// InstallSteps returns the root commands that install the helper binary (a copy of self) and
// the sudoers drop-in for user. The sudoers content is written by root from memory (never via
// a user-writable file), validated with visudo, and only then moved into place.
func InstallSteps(self, user string) ([]Step, error) {
	content, err := SudoersContent(user)
	if err != nil {
		return nil, err
	}
	g := rootGroup()
	return []Step{
		{Args: []string{"install", "-d", "-m", "0755", "-o", "root", "-g", g, filepath.Dir(InstallPath)}},
		{Args: []string{"install", "-m", "0755", "-o", "root", "-g", g, self, InstallPath}},
		{Args: []string{"install", "-d", "-m", "0755", filepath.Dir(SudoersPath)}},
		{Args: []string{"tee", sudoersStaging}, Stdin: content},
		{Args: []string{"chown", "root:" + g, sudoersStaging}},
		{Args: []string{"chmod", "0440", sudoersStaging}},
		{Args: []string{"visudo", "-cf", sudoersStaging}},
		{Args: []string{"mv", "-f", sudoersStaging, SudoersPath}},
	}, nil
}

// UninstallCommands returns the root commands that remove the helper and sudoers drop-in.
func UninstallCommands() [][]string {
	return [][]string{{"rm", "-f", SudoersPath, InstallPath}}
}

// Installed reports whether the helper is installed root-owned, in a directory chain that only
// root can modify, and the sudoers drop-in exists.
func Installed() bool {
	if !rootOnly(InstallPath) {
		return false
	}
	for dir := filepath.Dir(InstallPath); ; dir = filepath.Dir(dir) {
		if !rootOnly(dir) {
			return false
		}
		if dir == "/" {
			break
		}
	}
	_, err := os.Stat(SudoersPath)
	return err == nil
}

// rootOnly reports whether path is owned by root and not writable by group or others.
func rootOnly(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o022 != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0
}

// SecureParents reports an error if any directory above InstallPath could be modified by a
// non-root user, which would let them replace the helper and gain passwordless root.
func SecureParents() error {
	for dir := filepath.Dir(filepath.Dir(InstallPath)); ; dir = filepath.Dir(dir) {
		if !rootOnly(dir) {
			return errs.New(errs.Unsupported, "%s is writable by non-root users; refusing to install a privileged helper below it", dir).
				WithHint("fix its ownership (sudo chown root %s && sudo chmod go-w %s) and re-run `wpf setup`", dir, dir)
		}
		if dir == "/" {
			return nil
		}
	}
}
