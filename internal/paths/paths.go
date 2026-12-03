// Package paths centralizes every on-disk location wpf uses outside of site directories.
//
// Everything lives under a single home directory (default ~/.wpf, override with WPF_HOME)
// so it is easy to inspect, back up, or wipe.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

// Paths resolves locations relative to the wpf home directory.
type Paths struct {
	Home string
}

// Default returns paths rooted at $WPF_HOME or ~/.wpf.
func Default() (Paths, error) {
	if h := os.Getenv("WPF_HOME"); h != "" {
		abs, err := filepath.Abs(h)
		if err != nil {
			return Paths{}, fmt.Errorf("resolve WPF_HOME: %w", err)
		}
		return Paths{Home: abs}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("find home directory: %w", err)
	}
	return Paths{Home: filepath.Join(home, ".wpf")}, nil
}

func (p Paths) join(elem ...string) string {
	return filepath.Join(append([]string{p.Home}, elem...)...)
}

// Config is the global configuration file.
func (p Paths) Config() string { return p.join("config.json") }

// Registry is the site registry file.
func (p Paths) Registry() string { return p.join("sites.json") }

// CADir holds the local certificate authority.
func (p Paths) CADir() string { return p.join("ca") }

// CertsDir caches issued leaf certificates.
func (p Paths) CertsDir() string { return p.join("ca", "certs") }

// CABundle is the CA bundle (system roots + local CA) handed to PHP.
func (p Paths) CABundle() string { return p.join("ca", "bundle.pem") }

// Runtimes is where downloaded PHP / database / tool binaries are extracted.
func (p Paths) Runtimes() string { return p.join("runtimes") }

// Downloads caches raw downloaded archives.
func (p Paths) Downloads() string { return p.join("cache", "downloads") }

// WordPressCache holds extracted WordPress core releases.
func (p Paths) WordPressCache() string { return p.join("cache", "wordpress") }

// Templates holds pre-initialized database data directories.
func (p Paths) Templates() string { return p.join("templates") }

// Run holds sockets, pid files and generated configs. It is safe to delete when nothing runs.
func (p Paths) Run() string { return p.join("run") }

// SiteRun is the per-site runtime directory. Kept short because unix socket paths are limited to ~104 bytes.
func (p Paths) SiteRun(id string) string { return p.join("run", id) }

// DaemonSocket is the control socket of the wpf daemon.
func (p Paths) DaemonSocket() string { return p.join("run", "wpfd.sock") }

// DaemonPID is the pid file of the wpf daemon.
func (p Paths) DaemonPID() string { return p.join("run", "wpfd.pid") }

// DaemonState persists which sites should be running across daemon restarts.
func (p Paths) DaemonState() string { return p.join("state.json") }

// Logs holds global logs (daemon, mailpit).
func (p Paths) Logs() string { return p.join("logs") }

// DaemonLog is the daemon's log file.
func (p Paths) DaemonLog() string { return p.join("logs", "daemon.log") }

// MailpitData is the mailpit database directory.
func (p Paths) MailpitData() string { return p.join("mailpit") }

// Blueprints holds saved site blueprints.
func (p Paths) Blueprints() string { return p.join("blueprints") }

// Locks holds lock files.
func (p Paths) Locks() string { return p.join("locks") }

// Ensure creates the base directory layout. Sensitive directories (CA keys,
// runtime sockets/sessions, locks) are created with mode 0700.
func (p Paths) Ensure() error {
	for _, d := range []string{p.Home, p.Runtimes(), p.Downloads(), p.WordPressCache(), p.Templates(), p.Logs(), p.MailpitData(), p.Blueprints()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
	}
	for _, d := range []string{p.CADir(), p.CertsDir(), p.Run(), p.Locks()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
		if err := os.Chmod(d, 0o700); err != nil { //nolint:gosec // G302: directory requires execute bit (0700)
			return fmt.Errorf("chmod %s: %w", d, err)
		}
	}
	return nil
}
