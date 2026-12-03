package app

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/anandrajaram21/wp-fast/internal/daemon"
	"github.com/anandrajaram21/wp-fast/internal/db"
	"github.com/anandrajaram21/wp-fast/internal/runtime"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/wp"
)

// SiteInfo is the full description of a site returned by `wpf info` and most commands.
type SiteInfo struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Status    string            `json:"status"`
	Error     string            `json:"error,omitempty"`
	URL       string            `json:"url"`
	AdminURL  string            `json:"admin_url"`
	Domain    string            `json:"domain"`
	Aliases   []string          `json:"aliases,omitempty"`
	HTTPS     bool              `json:"https"`
	Path      string            `json:"path"`
	WebRoot   string            `json:"webroot"`
	PHP       string            `json:"php"`
	WordPress string            `json:"wordpress,omitempty"`
	Multisite string            `json:"multisite,omitempty"`
	Platform  string            `json:"platform,omitempty"`
	VIP       *VIPInfo          `json:"vip,omitempty"`
	Database  DBInfo            `json:"database"`
	MailURL   string            `json:"mail_url"`
	Logs      map[string]string `json:"logs"`
}

// VIPInfo describes a WordPress VIP site.
type VIPInfo struct {
	// MUPlugins is the vip-go-mu-plugins-built commit pinned in wpf.json.
	MUPlugins string `json:"mu_plugins"`
	// MUPluginsInstalled is the commit currently in wp-content/mu-plugins (synced on start).
	MUPluginsInstalled string `json:"mu_plugins_installed,omitempty"`
	// Repo is the absolute path of the linked VIP application repository.
	Repo string `json:"repo,omitempty"`
}

// DBInfo describes how to connect to a site's database.
type DBInfo struct {
	Engine   string `json:"engine"`
	Version  string `json:"version"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Socket   string `json:"socket"`
	Name     string `json:"name"`
	User     string `json:"user"`
	Password string `json:"password"`
	URL      string `json:"url"`
}

// SiteSummary is a compact row for `wpf list`.
type SiteSummary struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	URL    string `json:"url"`
	PHP    string `json:"php"`
	DB     string `json:"database"`
	Path   string `json:"path"`
}

// statuses fetches live status for all sites from the daemon (all "stopped" if it is down).
func (a *App) statuses(ctx context.Context) map[string]daemon.SiteStatus {
	out := map[string]daemon.SiteStatus{}
	st, err := a.Daemon.Status(ctx)
	if err != nil {
		return out
	}
	for _, s := range st.Sites {
		out[s.ID] = s
	}
	return out
}

func statusOf(m map[string]daemon.SiteStatus, id string) (string, string) {
	if s, ok := m[id]; ok {
		return s.State, s.Error
	}
	return daemon.SiteStopped, ""
}

// List returns all sites.
func (a *App) List(ctx context.Context) ([]SiteSummary, error) {
	entries, err := a.Registry.List()
	if err != nil {
		return nil, err
	}
	st := a.statuses(ctx)
	out := make([]SiteSummary, 0, len(entries))
	for _, e := range entries {
		row := SiteSummary{ID: e.ID, Name: e.Name, Path: e.Path}
		row.Status, _ = statusOf(st, e.ID)
		if s, err := site.Load(e); err == nil {
			row.URL = a.URLs.Home(s)
			row.PHP = s.Manifest.PHP
			row.DB = s.Manifest.Database.String()
		} else {
			row.Status = "missing"
		}
		out = append(out, row)
	}
	return out, nil
}

// Info describes one site.
func (a *App) Info(ctx context.Context, query string) (*SiteInfo, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	return a.info(ctx, s), nil
}

func (a *App) info(ctx context.Context, s *site.Site) *SiteInfo {
	l := a.Layout(s)
	status, siteErr := statusOf(a.statuses(ctx), s.ID)
	phpVersion, err := runtime.ResolveVersion(runtime.KindPHP, s.Manifest.PHP)
	if err != nil || phpVersion == "" {
		phpVersion = s.Manifest.PHP
	}
	dbVersion, err := runtime.ResolveVersion(runtime.Kind(s.Manifest.Database.Engine), s.Manifest.Database.Version)
	if err != nil || dbVersion == "" {
		dbVersion = s.Manifest.Database.Version
	}
	var vip *VIPInfo
	if s.Manifest.IsVIP() {
		vip = &VIPInfo{MUPluginsInstalled: wp.VIPMUPluginsCommit(s.WebRoot())}
		if v := s.Manifest.VIP; v != nil {
			vip.MUPlugins = v.MUPlugins
			if v.Repo != "" {
				vip.Repo = v.Repo
				if !filepath.IsAbs(vip.Repo) {
					vip.Repo = filepath.Join(s.Path, vip.Repo)
				}
			}
		}
	}
	return &SiteInfo{
		ID:        s.ID,
		Name:      s.Name,
		Status:    status,
		Error:     siteErr,
		URL:       a.URLs.Home(s),
		AdminURL:  a.URLs.Admin(s),
		Domain:    s.Manifest.Domain,
		Aliases:   s.Manifest.Aliases,
		HTTPS:     s.Manifest.HTTPS,
		Path:      s.Path,
		WebRoot:   s.WebRoot(),
		PHP:       phpVersion,
		WordPress: wp.Version(s.WebRoot()),
		Multisite: s.Manifest.Multisite,
		Platform:  s.Manifest.Platform,
		VIP:       vip,
		Database: DBInfo{
			Engine:   s.Manifest.Database.Engine,
			Version:  dbVersion,
			Host:     "127.0.0.1",
			Port:     s.DBPort,
			Socket:   l.MySQLSocket(),
			Name:     db.Name,
			User:     db.User,
			Password: db.Password,
			URL:      fmt.Sprintf("mysql://%s:%s@127.0.0.1:%d/%s", db.User, db.Password, s.DBPort, db.Name),
		},
		MailURL: a.MailURL(),
		Logs:    l.LogFiles(),
	}
}
