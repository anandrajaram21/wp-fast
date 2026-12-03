// Package services generates configuration for, and describes how to supervise, the native
// processes behind a site: php-fpm, a MySQL/MariaDB server, and the shared Mailpit instance.
package services

import (
	"path/filepath"

	"github.com/anandrajaram21/wp-fast/internal/paths"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

// Layout locates a site's runtime files. Generated configs, sockets and pid files live in the
// short per-site run directory (~/.wpf/run/<id>); logs and data live in the site directory.
type Layout struct {
	Site *site.Site
	Run  string
}

// NewLayout returns the layout for a site.
func NewLayout(p paths.Paths, s *site.Site) Layout {
	return Layout{Site: s, Run: p.SiteRun(s.ID)}
}

func (l Layout) run(name string) string { return filepath.Join(l.Run, name) }

func (l Layout) PHPIni() string      { return l.run("php.ini") }
func (l Layout) PHPCLIIni() string   { return l.run("php-cli.ini") }
func (l Layout) FPMConf() string     { return l.run("php-fpm.conf") }
func (l Layout) FPMSocket() string   { return l.run("php-fpm.sock") }
func (l Layout) FPMPID() string      { return l.run("php-fpm.pid") }
func (l Layout) Sessions() string    { return l.run("sessions") }
func (l Layout) LoginDir() string    { return l.run("login") }
func (l Layout) MySQLConf() string   { return l.run("my.cnf") }
func (l Layout) MySQLSocket() string { return l.run("mysqld.sock") }
func (l Layout) MySQLPID() string    { return l.run("mysqld.pid") }
func (l Layout) MySQLFiles() string  { return l.run("mysql-files") }
func (l Layout) BinDir() string      { return l.run("bin") }

func (l Layout) logs(elem ...string) string {
	return filepath.Join(append([]string{l.Site.LogsDir()}, elem...)...)
}

func (l Layout) PHPErrorLog() string { return l.logs("php", "error.log") }
func (l Layout) FPMLog() string      { return l.logs("php", "fpm.log") }
func (l Layout) MySQLLog() string    { return l.logs("mysql", "error.log") }
func (l Layout) AccessLog() string   { return l.logs("web", "access.log") }
func (l Layout) WebErrorLog() string { return l.logs("web", "error.log") }

// PHPOverridesDir holds user .ini overrides (scanned via PHP_INI_SCAN_DIR).
func (l Layout) PHPOverridesDir() string { return filepath.Join(l.Site.ConfDir(), "php") }

// MySQLOverrides is a user-editable my.cnf fragment included by the generated config.
func (l Layout) MySQLOverrides() string { return filepath.Join(l.Site.ConfDir(), "mysql", "my.cnf") }

// LogFiles maps service names to log paths (used by `wpf logs`).
func (l Layout) LogFiles() map[string]string {
	return map[string]string{
		"php":    l.PHPErrorLog(),
		"fpm":    l.FPMLog(),
		"mysql":  l.MySQLLog(),
		"access": l.AccessLog(),
		"web":    l.WebErrorLog(),
	}
}
