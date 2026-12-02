package app

import (
	"context"
	"fmt"
	"net"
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
		detail := "not running (starts automatically with `wpf start`)"
		for _, port := range []int{a.Config.HTTPPort, a.Config.HTTPSPort} {
			if inUse(port) {
				detail = fmt.Sprintf("not running, and port %d is in use by another program", port)
				r.add(Step{Name: "daemon", OK: false, Detail: detail, Fix: fmt.Sprintf("stop the other web server using port %d (check with `lsof -nP -iTCP:%d -sTCP:LISTEN`), or change ports with `wpf config set https_port 8443`", port, port)})
				break
			}
		}
		if detail == "not running (starts automatically with `wpf start`)" {
			r.add(Step{Name: "daemon", OK: true, Detail: detail})
		}
	} else {
		r.add(Step{Name: "daemon", OK: true, Detail: fmt.Sprintf("running %s (pid %d), mailpit %s", st.Version, st.PID, st.Mailpit)})
	}
	r.add(Step{Name: "autostart", OK: true, Detail: map[bool]string{true: "daemon starts at login", false: "off (enable with `wpf daemon autostart`)"}[AutostartInstalled()]})

	m := &hosts.Manager{File: hosts.DefaultFile}
	entries, _ := a.Registry.List()
	for _, e := range entries {
		s, err := site.Load(e)
		if err != nil {
			r.add(Step{Name: "site:" + e.Name, OK: false, Detail: err.Error(), Fix: fmt.Sprintf("restore %s or run `wpf delete %s --keep-files`", e.Path, e.Name)})
			continue
		}
		if !m.Lookup(s.Manifest.Domain) {
			r.add(Step{Name: "site:" + s.Name, OK: false, Detail: s.Manifest.Domain + " is missing from /etc/hosts", Fix: "wpf setup"})
			continue
		}
		r.add(Step{Name: "site:" + s.Name, OK: true, Detail: a.URLs.Home(s)})
	}
	return r
}

func inUse(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
