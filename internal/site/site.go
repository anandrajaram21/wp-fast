package site

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Entry is a site's machine-local registration (ids and ports are not portable, so they
// live in ~/.wpf/sites.json rather than in the site's manifest).
type Entry struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Domain    string    `json:"domain"`
	Path      string    `json:"path"`
	DBPort    int       `json:"db_port"`
	CreatedAt time.Time `json:"created_at"`
}

// Site is a registered site with its manifest loaded.
type Site struct {
	Entry
	Manifest *Manifest
}

// Load reads the manifest for a registry entry.
func Load(e Entry) (*Site, error) {
	m, err := ReadManifest(e.Path)
	if err != nil {
		return nil, fmt.Errorf("site %s: %w", e.Name, err)
	}
	return &Site{Entry: e, Manifest: m}, nil
}

// WebRoot is the absolute document root.
func (s *Site) WebRoot() string { return filepath.Join(s.Path, s.Manifest.WebRoot) }

// LogsDir is the site's log directory.
func (s *Site) LogsDir() string { return filepath.Join(s.Path, "logs") }

// ConfDir holds user-editable configuration overrides.
func (s *Site) ConfDir() string { return filepath.Join(s.Path, "conf") }

// StateDir holds machine state that lives with the site (database files).
func (s *Site) StateDir() string { return filepath.Join(s.Path, ".wpf") }

// DataDir is the database data directory.
func (s *Site) DataDir() string { return filepath.Join(s.StateDir(), "db") }

// SQLDir is where database dumps are written (exports, backups).
func (s *Site) SQLDir() string { return filepath.Join(s.Path, "app", "sql") }

// Hostnames returns every hostname that routes to this site.
func (s *Site) Hostnames() []string {
	hosts := []string{s.Manifest.Domain}
	if !strings.HasPrefix(s.Manifest.Domain, "www.") && len("www."+s.Manifest.Domain) <= 253 {
		hosts = append(hosts, "www."+s.Manifest.Domain)
	}
	return append(hosts, s.Manifest.Aliases...)
}

// URLs computes the public URLs of a site for a given router port configuration.
type URLs struct {
	httpPort, httpsPort int
}

// NewURLs creates a URL builder.
func NewURLs(httpPort, httpsPort int) URLs { return URLs{httpPort: httpPort, httpsPort: httpsPort} }

// Home returns the site's home URL (no trailing slash).
func (u URLs) Home(s *Site) string { return u.ForDomain(s.Manifest.Domain, s.Manifest.HTTPS) }

// ForDomain returns the base URL for a hostname.
func (u URLs) ForDomain(domain string, https bool) string {
	if https {
		if u.httpsPort == 443 {
			return "https://" + domain
		}
		return fmt.Sprintf("https://%s:%d", domain, u.httpsPort)
	}
	if u.httpPort == 80 {
		return "http://" + domain
	}
	return fmt.Sprintf("http://%s:%d", domain, u.httpPort)
}

// Admin returns the wp-admin URL.
func (u URLs) Admin(s *Site) string { return u.Home(s) + "/wp-admin/" }
