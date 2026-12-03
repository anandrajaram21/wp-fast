// Package privileged runs commands as root via sudo, preferring non-interactive sudo and
// falling back to an interactive password prompt only when a terminal is attached.
package privileged

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

// Runner executes commands; injectable for tests.
type Runner interface {
	Run(ctx context.Context, stdin io.Reader, name string, args ...string) ([]byte, error)
}

// Exec runs commands with os/exec and returns their combined output.
type Exec struct{}

// Run implements Runner.
func (Exec) Run(ctx context.Context, stdin io.Reader, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = stdin
	// Force C locale on non-interactive sudo probes so needsPassword() matches regardless of user locale.
	if name == "sudo" && len(args) > 0 && args[0] == "-n" {
		cmd.Env = append(os.Environ(), "LC_ALL=C")
	}
	return cmd.CombinedOutput()
}

// IsTerminal reports whether f is attached to a terminal.
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	_, err := unix.IoctlGetTermios(int(f.Fd()), ioctlReadTermios)
	return err == nil
}

// Elevator runs commands as root. The zero value is not usable; set Runner.
type Elevator struct {
	Runner      Runner
	Interactive bool

	// Overridable in tests; nil means "ask the OS".
	isRoot func() bool
	isTTY  func() bool
}

// Sudo runs name+args as root. Already root: run directly. Otherwise try `sudo -n`; if that
// needs a password and interactive is set with a terminal on stdin, run `sudo` so the user can
// type it (sudo prompts on /dev/tty). Otherwise return errs.SetupRequired.
func Sudo(ctx context.Context, interactive bool, stdin io.Reader, name string, args ...string) error {
	return Elevator{Runner: Exec{}, Interactive: interactive}.Run(ctx, stdin, name, args...)
}

// Run runs name+args as root according to the Elevator's policy.
func (e Elevator) Run(ctx context.Context, stdin io.Reader, name string, args ...string) error {
	// Buffer stdin so each attempt sees the full input (exec may consume a non-file reader).
	var input []byte
	if stdin != nil {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return fmt.Errorf("read input for %s: %w", name, err)
		}
		input = b
	}
	run := func(cmd string, argv ...string) ([]byte, error) {
		return e.Runner.Run(ctx, bytes.NewReader(input), cmd, argv...)
	}
	cmdline := strings.Join(append([]string{name}, args...), " ")

	if e.root() {
		if out, err := run(name, args...); err != nil {
			return processErr(cmdline, out, err)
		}
		return nil
	}
	out, err := run("sudo", append([]string{"-n", "--", name}, args...)...)
	if err == nil {
		return nil
	}
	if !needsPassword(out) {
		return processErr(cmdline, out, err)
	}
	if !e.Interactive || !e.tty() {
		return errs.New(errs.SetupRequired, "administrator privileges required to run %s", name).
			WithHint("run `wpf setup` once in a terminal")
	}
	if out, err := run("sudo", append([]string{"--", name}, args...)...); err != nil {
		return processErr(cmdline, out, err)
	}
	return nil
}

func (e Elevator) root() bool {
	if e.isRoot != nil {
		return e.isRoot()
	}
	return os.Geteuid() == 0
}

func (e Elevator) tty() bool {
	if e.isTTY != nil {
		return e.isTTY()
	}
	return IsTerminal(os.Stdin)
}

func needsPassword(out []byte) bool {
	s := strings.ToLower(string(out))
	return strings.Contains(s, "password is required") || strings.Contains(s, "a terminal is required")
}

func processErr(cmdline string, out []byte, err error) error {
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		return errs.Wrap(err, errs.ProcessFailed, "%s failed", cmdline)
	}
	return errs.Wrap(err, errs.ProcessFailed, "%s failed: %s", cmdline, msg)
}
