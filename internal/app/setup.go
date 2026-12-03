package app

import (
	"context"
	"os"
	"os/user"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/certs"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/helper"
	"github.com/anandrajaram21/wp-fast/internal/privileged"
	"github.com/anandrajaram21/wp-fast/internal/services"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

// SetupOptions configures Setup.
type SetupOptions struct {
	NoDownload bool `json:"no_download,omitempty"`
	Autostart  bool `json:"autostart,omitempty"`
}

// Step is one item of a setup or doctor report.
type Step struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
	Fix    string `json:"fix,omitempty"`
}

// Report is a list of steps.
type Report struct {
	OK    bool   `json:"ok"`
	Steps []Step `json:"steps"`
}

func (r *Report) add(s Step) {
	r.Steps = append(r.Steps, s)
	r.OK = true
	for _, st := range r.Steps {
		if !st.OK {
			r.OK = false
		}
	}
}

// Setup performs one-time machine setup: trusted HTTPS, hosts-file access, runtimes, daemon.
// It asks for an administrator password at most once per privileged step.
func (a *App) Setup(ctx context.Context, o SetupOptions) (*Report, error) {
	r := &Report{}
	sudo := func(cmds [][]string) error {
		for _, c := range cmds {
			if err := privileged.Sudo(ctx, a.Interactive, nil, c[0], c[1:]...); err != nil {
				return err
			}
		}
		return nil
	}

	// 1. Local certificate authority.
	if err := a.ensureCA(); err != nil {
		return nil, err
	}
	ca, err := certs.Load(a.Paths.CADir())
	if err != nil {
		return nil, err
	}
	switch {
	case certs.IsTrusted(ctx, ca):
		r.add(Step{Name: "https", OK: true, Detail: "local certificate authority is trusted"})
	default:
		cmds := certs.TrustCommands(ca)
		if cmds == nil {
			r.add(Step{Name: "https", OK: false, Detail: "cannot trust the CA automatically on this system", Fix: certs.NixOSInstructions(ca)})
			break
		}
		a.Logf("trusting the local HTTPS certificate authority (administrator password may be requested)")
		if err := sudo(cmds); err != nil {
			r.add(Step{Name: "https", OK: false, Detail: errs.As(err).Message, Fix: "run `wpf setup` in a terminal"})
		} else {
			fp := ca.Fingerprint()
			if len(fp) > 16 {
				fp = fp[:16]
			}
			r.add(Step{Name: "https", OK: true, Detail: "trusted local certificate authority " + fp})
		}
	}

	// 2. Hosts-file helper (lets wpf add site domains to /etc/hosts without prompting).
	if helper.Installed() {
		r.add(Step{Name: "hosts-helper", OK: true, Detail: "installed at " + helper.InstallPath})
	} else if err := a.installHelper(ctx); err != nil {
		r.add(Step{Name: "hosts-helper", OK: false, Detail: errs.As(err).Message, Fix: "run `wpf setup` in a terminal"})
	} else {
		r.add(Step{Name: "hosts-helper", OK: true, Detail: "installed at " + helper.InstallPath})
	}

	// 3. Privileged ports on Linux.
	if goruntime.GOOS == "linux" && (a.Config.HTTPPort < 1024 || a.Config.HTTPSPort < 1024) {
		minPort := min(a.Config.HTTPPort, a.Config.HTTPSPort)
		if err := ensureLinuxPorts(ctx, a.Interactive, minPort); err != nil {
			r.add(Step{Name: "ports", OK: false, Detail: errs.As(err).Message, Fix: "sudo sysctl -w net.ipv4.ip_unprivileged_port_start=" + strconv.Itoa(minPort)})
		} else {
			r.add(Step{Name: "ports", OK: true, Detail: "unprivileged processes may bind configured ports"})
		}
	}

	// 4. Hosts entries for existing sites.
	if w := a.syncHosts(ctx); w != "" {
		r.add(Step{Name: "hosts", OK: false, Detail: w})
	} else {
		r.add(Step{Name: "hosts", OK: true, Detail: "/etc/hosts is up to date"})
	}

	// 5. Default runtimes, so the first `wpf create` is fast.
	if !o.NoDownload {
		spec, err := site.ParseDatabaseSpec(a.Config.DefaultDatabase)
		if err != nil {
			return nil, err
		}
		m := &site.Manifest{PHP: a.Config.DefaultPHP, Database: spec}
		p, err := a.prepare(ctx, m)
		if err == nil {
			_, _, err = a.Runtimes.WordPress(ctx, "latest")
		}
		if err == nil {
			err = services.EnsureTemplate(ctx, a.Paths, p.db, a.Logf)
		}
		if err != nil {
			r.add(Step{Name: "runtimes", OK: false, Detail: errs.As(err).Message, Fix: "check your connection and re-run `wpf setup`"})
		} else {
			r.add(Step{Name: "runtimes", OK: true, Detail: "PHP " + p.php.Version + ", " + p.db.Engine + " " + p.db.Version + ", Mailpit, WP-CLI, WordPress"})
		}
	}

	// 6. Daemon (router on :80/:443).
	if o.Autostart {
		if path, err := a.InstallAutostart(ctx); err != nil {
			r.add(Step{Name: "autostart", OK: false, Detail: errs.As(err).Message})
		} else {
			r.add(Step{Name: "autostart", OK: true, Detail: path})
		}
	}
	if _, err := a.Daemon.Ensure(ctx, a.Logf); err != nil {
		e := errs.As(err)
		r.add(Step{Name: "daemon", OK: false, Detail: e.Message, Fix: e.Hint})
	} else {
		r.add(Step{Name: "daemon", OK: true, Detail: "router listening on :" + strconv.Itoa(a.Config.HTTPPort) + " and :" + strconv.Itoa(a.Config.HTTPSPort)})
	}
	return r, nil
}

func (a *App) installHelper(ctx context.Context) error {
	u, err := user.Current()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	if err := helper.SecureParents(); err != nil {
		return err
	}
	steps, err := helper.InstallSteps(exe, u.Username)
	if err != nil {
		return err
	}
	a.Logf("installing the hosts-file helper (administrator password may be requested)")
	for _, st := range steps {
		if err := privileged.Sudo(ctx, a.Interactive, strings.NewReader(st.Stdin), st.Args[0], st.Args[1:]...); err != nil {
			return err
		}
	}
	return nil
}

func ensureLinuxPorts(ctx context.Context, interactive bool, targetPort int) error {
	b, err := os.ReadFile("/proc/sys/net/ipv4/ip_unprivileged_port_start")
	if err == nil {
		if n, perr := strconv.Atoi(strings.TrimSpace(string(b))); perr == nil && n <= targetPort {
			return nil
		}
	}
	setting := "net.ipv4.ip_unprivileged_port_start=" + strconv.Itoa(targetPort)
	if err := privileged.Sudo(ctx, interactive, nil, "sysctl", "-w", setting); err != nil {
		return err
	}
	return privileged.Sudo(ctx, interactive, strings.NewReader(setting+"\n"), "tee", "/etc/sysctl.d/50-wpf.conf")
}

// Uninstall reverses Setup's privileged changes (CA trust, helper, hosts entries, autostart).
func (a *App) Uninstall(ctx context.Context) (*Report, error) {
	r := &Report{OK: true}
	sudo := func(cmds [][]string) error {
		for _, c := range cmds {
			if err := privileged.Sudo(ctx, a.Interactive, nil, c[0], c[1:]...); err != nil {
				return err
			}
		}
		return nil
	}
	if _, err := a.Daemon.Status(ctx); err == nil {
		if err := a.Daemon.Shutdown(ctx, false); err != nil {
			r.add(Step{Name: "daemon", OK: false, Detail: errs.As(err).Message})
		} else {
			r.add(Step{Name: "daemon", OK: true, Detail: "stopped"})
		}
	}
	if err := a.RemoveAutostart(ctx); err != nil {
		r.add(Step{Name: "autostart", OK: false, Detail: errs.As(err).Message})
	}
	if ca, err := certs.Load(a.Paths.CADir()); err == nil {
		cmds := certs.UntrustCommands(ca)
		if cmds == nil {
			r.add(Step{Name: "https", OK: false, Detail: "cannot untrust CA automatically on this system", Fix: "remove " + ca.CertPath() + " from your system configuration"})
		} else if err := sudo(cmds); err != nil {
			r.add(Step{Name: "https", OK: false, Detail: errs.As(err).Message, Fix: "run `wpf uninstall` in a terminal"})
		} else {
			r.add(Step{Name: "https", OK: true, Detail: "removed CA trust"})
		}
	}
	if helper.Installed() {
		if err := privileged.Sudo(ctx, a.Interactive, strings.NewReader(""), helper.InstallPath, "hosts-sync"); err != nil {
			r.add(Step{Name: "hosts", OK: false, Detail: errs.As(err).Message, Fix: "remove the wpf managed block from /etc/hosts"})
		} else {
			r.add(Step{Name: "hosts", OK: true, Detail: "removed wpf entries from /etc/hosts"})
		}
	}
	if err := sudo(helper.UninstallCommands()); err != nil {
		r.add(Step{Name: "hosts-helper", OK: false, Detail: errs.As(err).Message})
	} else {
		r.add(Step{Name: "hosts-helper", OK: true, Detail: "removed"})
	}
	if goruntime.GOOS == "linux" {
		if _, err := os.Stat("/etc/sysctl.d/50-wpf.conf"); err == nil {
			if err := privileged.Sudo(ctx, a.Interactive, nil, "rm", "-f", "/etc/sysctl.d/50-wpf.conf"); err != nil {
				r.add(Step{Name: "ports", OK: false, Detail: errs.As(err).Message})
			} else {
				r.add(Step{Name: "ports", OK: true, Detail: "removed /etc/sysctl.d/50-wpf.conf"})
			}
		}
	}
	return r, nil
}
