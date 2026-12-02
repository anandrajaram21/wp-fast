package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
)

const launchdLabel = "dev.wpf.daemon"

func launchdPlist() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
}

func systemdUnit() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "systemd", "user", "wpf.service")
}

// AutostartInstalled reports whether the daemon starts at login.
func AutostartInstalled() bool {
	if goruntime.GOOS == "darwin" {
		return fsutil.Exists(launchdPlist())
	}
	return fsutil.Exists(systemdUnit())
}

// InstallAutostart registers the daemon to start at login (launchd on macOS, systemd --user on Linux).
// Sites that were running when the machine shut down come back automatically.
func (a *App) InstallAutostart(ctx context.Context) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	switch goruntime.GOOS {
	case "darwin":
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
`, launchdLabel, exe, a.Paths.Home, a.Paths.DaemonLog(), a.Paths.DaemonLog())
		if err := os.MkdirAll(filepath.Dir(launchdPlist()), 0o755); err != nil {
			return "", err
		}
		if err := fsutil.WriteFileAtomic(launchdPlist(), []byte(plist), 0o644); err != nil {
			return "", err
		}
		// Hand the daemon over to launchd: stop ours (keeping sites), then bootstrap.
		if _, err := a.Daemon.Status(ctx); err == nil {
			_ = a.Daemon.Shutdown(ctx, true)
		}
		domain := "gui/" + strconv.Itoa(os.Getuid())
		_ = exec.CommandContext(ctx, "launchctl", "bootout", domain+"/"+launchdLabel).Run()
		if out, err := exec.CommandContext(ctx, "launchctl", "bootstrap", domain, launchdPlist()).CombinedOutput(); err != nil {
			return "", errs.New(errs.ProcessFailed, "launchctl bootstrap: %s", out)
		}
		return launchdPlist(), nil
	case "linux":
		unit := fmt.Sprintf("[Unit]\nDescription=wpf local WordPress daemon\n\n[Service]\nExecStart=%s daemon run\nEnvironment=WPF_HOME=%s\nRestart=on-failure\n\n[Install]\nWantedBy=default.target\n", exe, a.Paths.Home)
		if err := os.MkdirAll(filepath.Dir(systemdUnit()), 0o755); err != nil {
			return "", err
		}
		if err := fsutil.WriteFileAtomic(systemdUnit(), []byte(unit), 0o644); err != nil {
			return "", err
		}
		if _, err := a.Daemon.Status(ctx); err == nil {
			_ = a.Daemon.Shutdown(ctx, true)
		}
		if out, err := exec.CommandContext(ctx, "systemctl", "--user", "enable", "--now", "wpf.service").CombinedOutput(); err != nil {
			return "", errs.New(errs.ProcessFailed, "systemctl: %s", out)
		}
		return systemdUnit(), nil
	}
	return "", errs.New(errs.Unsupported, "autostart is not supported on %s", goruntime.GOOS)
}

// RemoveAutostart unregisters the login item.
func (a *App) RemoveAutostart(ctx context.Context) error {
	switch goruntime.GOOS {
	case "darwin":
		_ = exec.CommandContext(ctx, "launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+launchdLabel).Run()
		if err := os.Remove(launchdPlist()); err != nil && !os.IsNotExist(err) {
			return err
		}
	case "linux":
		_ = exec.CommandContext(ctx, "systemctl", "--user", "disable", "--now", "wpf.service").Run()
		if err := os.Remove(systemdUnit()); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
