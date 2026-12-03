package app

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/buildinfo"
	"github.com/anandrajaram21/wp-fast/internal/certs"
	"github.com/anandrajaram21/wp-fast/internal/helper"
	"github.com/anandrajaram21/wp-fast/internal/hosts"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

// Doctor checks the machine and every site, returning actionable fixes.
func (a *App) Doctor(ctx context.Context) *Report {
	r := &Report{}
	r.add(Step{Name: "version", OK: true, Detail: buildinfo.String()})

	if ca, err := certs.Load(a.Paths.CADir()); err != nil {
		r.add(Step{Name: "https", OK: false, Detail: "no local certificate authority", Fix: "wpf setup"})
	} else if !certs.IsTrusted(ctx, ca) {
		r.add(Step{Name: "https", OK: false, Detail: "local certificate authority is not trusted; browsers will warn", Fix: "wpf setup"})
	} else {
		r.add(Step{Name: "https", OK: true, Detail: "local certificate authority is trusted"})
	}

	if helper.Installed() {
		r.add(Step{Name: "hosts-helper", OK: true})
	} else {
		r.add(Step{Name: "hosts-helper", OK: false, Detail: "wpf cannot update /etc/hosts without a password", Fix: "wpf setup"})
	}

	st, err := a.Daemon.Status(ctx)
	if err != nil {
		busy := false
		for _, pc := range []struct {
			key      string
			port     int
			fallback int
		}{
			{"http_port", a.Config.HTTPPort, 8080},
			{"https_port", a.Config.HTTPSPort, 8443},
		} {
			if inUse(ctx, pc.port) {
				busy = true
				r.add(Step{
					Name:   "daemon:" + pc.key,
					OK:     false,
					Detail: fmt.Sprintf("daemon not running, and port %d is in use by another program", pc.port),
					Fix:    fmt.Sprintf("stop the other web server using port %d (check with `lsof -nP -iTCP:%d -sTCP:LISTEN`), or run `wpf config set %s %d`", pc.port, pc.port, pc.key, pc.fallback),
				})
			}
		}
		if !busy {
			r.add(Step{Name: "daemon", OK: true, Detail: "not running (starts automatically with `wpf start`)"})
		}
	} else {
		r.add(Step{Name: "daemon", OK: true, Detail: fmt.Sprintf("running %s (pid %d), mailpit %s", st.Version, st.PID, st.Mailpit)})
	}
	if why := AutostartStale(); why != "" {
		r.add(Step{Name: "autostart", OK: false, Detail: "the login item won't start this wpf: " + why, Fix: "wpf daemon autostart"})
	} else {
		r.add(Step{Name: "autostart", OK: true, Detail: map[bool]string{true: "daemon starts at login", false: "off (enable with `wpf daemon autostart`)"}[AutostartInstalled()]})
	}

	m := hosts.FromEnv(false)
	if !m.Lookup(a.MailpitHost()) {
		r.add(Step{Name: "hosts:mailpit", OK: false, Detail: a.MailpitHost() + " is missing from /etc/hosts", Fix: "wpf setup"})
	}
	entries, err := a.Registry.List()
	if err != nil {
		r.add(Step{Name: "registry", OK: false, Detail: err.Error(), Fix: "inspect or fix " + a.Paths.Registry()})
		return r
	}
	for _, e := range entries {
		s, err := site.Load(e)
		if err != nil {
			r.add(Step{Name: "site:" + e.Name, OK: false, Detail: err.Error(), Fix: fmt.Sprintf("restore %s or run `wpf delete %s --keep-files`", e.Path, e.Name)})
			continue
		}
		var missing []string
		for _, h := range s.Hostnames() {
			if !m.Lookup(h) {
				missing = append(missing, h)
			}
		}
		if len(missing) > 0 {
			r.add(Step{Name: "site:" + s.Name, OK: false, Detail: strings.Join(missing, ", ") + " missing from /etc/hosts", Fix: "wpf setup"})
			continue
		}
		r.add(Step{Name: "site:" + s.Name, OK: true, Detail: a.URLs.Home(s)})
	}
	return r
}

func inUse(ctx context.Context, port int) bool {
	d := net.Dialer{Timeout: 300 * time.Millisecond}
	c, err := d.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
