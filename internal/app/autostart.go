package app

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strconv"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
)

const launchdLabel = "dev.wpf.daemon"

func launchdPlist() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), nil
}

func systemdUnit() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".config", "systemd", "user", "wpf.service"), nil
}

var (
	plistProgramRe = regexp.MustCompile(`<key>ProgramArguments</key>\s*<array>\s*<string>([^<]*)</string>`)
	unitExecRe     = regexp.MustCompile(`(?m)^ExecStart=(?:"((?:[^"\\]|\\.)*)"|(\S+))`)
)

// autostartExe is the binary the login item runs: the path wpf was invoked by, without resolving
// symlinks. Package managers (Nix profiles, Homebrew) expose wpf through a stable symlink whose
// target changes on every update, so the resolved path would go stale (and on Nix eventually be
// garbage-collected).
func autostartExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Abs(exe)
}

// AutostartExe returns the binary the installed login item runs, if one is installed.
func AutostartExe() (string, bool) {
	var p string
	var err error
	if goruntime.GOOS == "darwin" {
		p, err = launchdPlist()
	} else {
		p, err = systemdUnit()
	}
	if err != nil {
		return "", false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	return parseAutostartExe(string(b))
}

func parseAutostartExe(s string) (string, bool) {
	if m := plistProgramRe.FindStringSubmatch(s); m != nil {
		return html.UnescapeString(m[1]), true
	}
	if m := unitExecRe.FindStringSubmatch(s); m != nil {
		if m[1] != "" {
			return strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(m[1]), true
		}
		return m[2], true
	}
	return "", false
}

// AutostartStale reports why the login item would not start this wpf: its binary is gone, or it
// resolves to a different binary than the one running. Empty when it is fine or not installed.
func AutostartStale() string {
	exe, ok := AutostartExe()
	if !ok {
		return ""
	}
	target, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "it runs " + exe + ", which no longer exists"
	}
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	if target != self {
		return "it runs " + exe + ", not this wpf (" + self + ")"
	}
	return ""
}

// AutostartInstalled reports whether the daemon starts at login.
func AutostartInstalled() bool {
	if goruntime.GOOS == "darwin" {
		p, err := launchdPlist()
		return err == nil && fsutil.Exists(p)
	}
	p, err := systemdUnit()
	return err == nil && fsutil.Exists(p)
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func systemdQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// InstallAutostart registers the daemon to start at login (launchd on macOS, systemd --user on Linux).
// Sites that were running when the machine shut down come back automatically.
func (a *App) InstallAutostart(ctx context.Context) (string, error) {
	exe, err := autostartExe()
	if err != nil {
		return "", err
	}
	switch goruntime.GOOS {
	case "darwin":
		plistPath, err := launchdPlist()
		if err != nil {
			return "", err
		}
		plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array><string>%s</string><string>daemon</string><string>run</string></array>
  <key>EnvironmentVariables</key>
  <dict><key>WPF_HOME</key><string>%s</string></dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, xmlEscape(launchdLabel), xmlEscape(exe), xmlEscape(a.Paths.Home), xmlEscape(a.Paths.DaemonLog()), xmlEscape(a.Paths.DaemonLog()))
		if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
			return "", err
		}
		if err := fsutil.WriteFileAtomic(plistPath, []byte(plist), 0o644); err != nil {
			return "", err
		}
		// Hand the daemon over to launchd: stop ours (keeping sites), then bootstrap.
		if _, err := a.Daemon.Status(ctx); err == nil {
			if err := a.Daemon.Shutdown(ctx, true); err != nil {
				return "", err
			}
		} else if !errs.Is(err, errs.Unavailable) {
			return "", err
		}
		domain := "gui/" + strconv.Itoa(os.Getuid())
		_ = exec.CommandContext(ctx, "launchctl", "bootout", domain+"/"+launchdLabel).Run()
		if out, err := exec.CommandContext(ctx, "launchctl", "bootstrap", domain, plistPath).CombinedOutput(); err != nil {
			return "", errs.Wrap(err, errs.ProcessFailed, "launchctl bootstrap: %s", strings.TrimSpace(string(out))).
				WithHint("check %s and try `launchctl bootstrap %s %s`", plistPath, domain, plistPath)
		}
		return plistPath, nil
	case "linux":
		unitPath, err := systemdUnit()
		if err != nil {
			return "", err
		}
		unit := fmt.Sprintf("[Unit]\nDescription=wpf local WordPress daemon\n\n[Service]\nExecStart=%s daemon run\nEnvironment=%s\nRestart=on-failure\n\n[Install]\nWantedBy=default.target\n",
			systemdQuote(exe), systemdQuote("WPF_HOME="+a.Paths.Home))
		if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
			return "", err
		}
		if err := fsutil.WriteFileAtomic(unitPath, []byte(unit), 0o644); err != nil {
			return "", err
		}
		if _, err := a.Daemon.Status(ctx); err == nil {
			if err := a.Daemon.Shutdown(ctx, true); err != nil {
				return "", err
			}
		} else if !errs.Is(err, errs.Unavailable) {
			return "", err
		}
		_ = exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload").Run()
		if out, err := exec.CommandContext(ctx, "systemctl", "--user", "enable", "--now", "wpf.service").CombinedOutput(); err != nil {
			return "", errs.Wrap(err, errs.ProcessFailed, "systemctl: %s", strings.TrimSpace(string(out))).
				WithHint("ensure a systemd user session is active, then retry `wpf daemon autostart`")
		}
		return unitPath, nil
	}
	return "", errs.New(errs.Unsupported, "autostart is not supported on %s", goruntime.GOOS)
}

// RemoveAutostart unregisters the login item.
func (a *App) RemoveAutostart(ctx context.Context) error {
	switch goruntime.GOOS {
	case "darwin":
		plistPath, err := launchdPlist()
		if err != nil {
			return err
		}
		_ = exec.CommandContext(ctx, "launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+launchdLabel).Run()
		if err := os.Remove(plistPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	case "linux":
		unitPath, err := systemdUnit()
		if err != nil {
			return err
		}
		_ = exec.CommandContext(ctx, "systemctl", "--user", "disable", "--now", "wpf.service").Run()
		if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		_ = exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload").Run()
	}
	return nil
}
