// Package daemon implements wpfd: a single background process that owns the HTTP/HTTPS router,
// supervises every site's php-fpm and database server plus the shared Mailpit, and exposes a
// small JSON API over a unix socket. The CLI and MCP server are clients of this API.
package daemon

import "time"

// Status describes the daemon.
type Status struct {
	Version    string       `json:"version"`
	PID        int          `json:"pid"`
	StartedAt  time.Time    `json:"started_at"`
	Exe        string       `json:"exe"`
	ExeModTime int64        `json:"exe_mod_time"`
	HTTPPort   int          `json:"http_port"`
	HTTPSPort  int          `json:"https_port"`
	Mailpit    string       `json:"mailpit"`
	Sites      []SiteStatus `json:"sites"`
}

// SiteStatus describes one site's processes.
type SiteStatus struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"` // running | starting | stopped | failed
	PHP   string `json:"php"`
	DB    string `json:"db"`
	Error string `json:"error,omitempty"`
}

// Site states.
const (
	SiteRunning  = "running"
	SiteStarting = "starting"
	SiteStopped  = "stopped"
	SiteFailed   = "failed"
)

type persistedState struct {
	Running []string `json:"running"`
}
