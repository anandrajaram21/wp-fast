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

// Install locations.
const (
	InstallPath  = "/usr/local/libexec/wpf-helper"
	SudoersPath  = "/etc/sudoers.d/wpf"
	maxInput     = 64 << 10
	cmdHostsSync = "hosts-sync"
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

// PrepareSudoers writes the sudoers drop-in for user to a user-owned temp file, to be
// validated and installed by InstallCommands. Call cleanup when done.
func PrepareSudoers(user string) (path string, cleanup func(), err error) {
	content, err := SudoersContent(user)
	if err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp("", "wpf-sudoers-*")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.Remove(f.Name()) }
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		cleanup()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return f.Name(), cleanup, nil
}

func rootGroup() string {
	if runtime.GOOS == "darwin" {
		return "wheel"
	}
	return "root"
}

// InstallCommands returns the root commands that install the helper binary (a copy of self)
// and the sudoers drop-in prepared by PrepareSudoers at sudoersTmp. The drop-in is checked
// with visudo before it is installed.
func InstallCommands(self, sudoersTmp string) [][]string {
	g := rootGroup()
	return [][]string{
		{"install", "-d", "-m", "0755", filepath.Dir(InstallPath)},
		{"install", "-m", "0755", "-o", "root", "-g", g, self, InstallPath},
		{"visudo", "-cf", sudoersTmp},
		{"install", "-d", "-m", "0755", filepath.Dir(SudoersPath)},
		{"install", "-m", "0440", "-o", "root", "-g", g, sudoersTmp, SudoersPath},
	}
}

// UninstallCommands returns the root commands that remove the helper and sudoers drop-in.
func UninstallCommands() [][]string {
	return [][]string{{"rm", "-f", SudoersPath, InstallPath}}
}

// Installed reports whether the helper is installed root-owned and the sudoers drop-in exists.
func Installed() bool {
	info, err := os.Stat(InstallPath)
	if err != nil || info.Mode().Perm()&0o022 != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 {
		return false
	}
	_, err = os.Stat(SudoersPath)
	return err == nil
}
