// Package site models WordPress sites: the per-site manifest (wpf.json, committed alongside the
// code), the global registry of known sites, and lookup by name, domain, id or directory.
package site

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/tld"
)

// ManifestFile is the name of the per-site manifest.
const ManifestFile = "wpf.json"

// DefaultWebRoot is the document root used for new sites, relative to the site directory.
const DefaultWebRoot = "app/public"

// Multisite modes.
const (
	MultisiteNone         = ""
	MultisiteSubdirectory = "subdirectory"
	MultisiteSubdomain    = "subdomain"
)

// Database engines.
const (
	EngineMySQL   = "mysql"
	EngineMariaDB = "mariadb"
)

// Hosting platforms a site can emulate.
const (
	PlatformWordPress = ""    // plain WordPress
	PlatformVIP       = "vip" // WordPress VIP: platform mu-plugins, VIP wp-config, VIP repo layout
)

// VIPSpec holds the WordPress VIP settings of a site.
type VIPSpec struct {
	// MUPlugins is the pinned commit of Automattic/vip-go-mu-plugins-built.
	MUPlugins string `json:"mu_plugins,omitempty"`
	// Repo is the VIP code repository (themes, plugins, client-mu-plugins, vip-config, ...)
	// linked into wp-content, relative to the site directory.
	Repo string `json:"repo,omitempty"`
}

// SystemVersion means "use binaries found on PATH" instead of a managed download.
const SystemVersion = "system"

// DatabaseSpec selects the database server for a site.
type DatabaseSpec struct {
	Engine  string `json:"engine"`
	Version string `json:"version"`
}

func (d DatabaseSpec) String() string { return d.Engine + ":" + d.Version }

// ParseDatabaseSpec parses "mysql", "mysql:8.4", "mariadb:11.4" or "mysql:system".
func ParseDatabaseSpec(s string) (DatabaseSpec, error) {
	engine, version, _ := strings.Cut(strings.ToLower(strings.TrimSpace(s)), ":")
	switch engine {
	case EngineMySQL, EngineMariaDB:
	default:
		return DatabaseSpec{}, errs.New(errs.InvalidInput, "unknown database engine %q", engine).WithHint("use mysql:<version> or mariadb:<version>, e.g. mysql:8.4")
	}
	if version == "" {
		version = map[string]string{EngineMySQL: "8.4", EngineMariaDB: "11.4"}[engine]
	}
	if version != SystemVersion && !versionRe.MatchString(version) {
		return DatabaseSpec{}, errs.New(errs.InvalidInput, "invalid %s version %q", engine, version).WithHint("use e.g. %s:8.4 or %s:system", engine, engine)
	}
	return DatabaseSpec{Engine: engine, Version: version}, nil
}

// Manifest is the portable, committable description of a site (wpf.json).
type Manifest struct {
	Schema    string       `json:"$schema,omitempty"`
	Name      string       `json:"name"`
	Domain    string       `json:"domain"`
	Aliases   []string     `json:"aliases,omitempty"`
	HTTPS     bool         `json:"https"`
	PHP       string       `json:"php"`
	Database  DatabaseSpec `json:"database"`
	WebRoot   string       `json:"webroot"`
	Multisite string       `json:"multisite,omitempty"`
	Platform  string       `json:"platform,omitempty"`
	VIP       *VIPSpec     `json:"vip,omitempty"`
}

// IsVIP reports whether the site runs in WordPress VIP mode.
func (m *Manifest) IsVIP() bool { return m.Platform == PlatformVIP }

var (
	nameRe    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	domainRe  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,62}$`)
	versionRe = regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`)
	commitRe  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// ValidName reports whether s is a valid site name.
func ValidName(s string) bool { return nameRe.MatchString(s) }

// ValidDomain reports whether s is a valid hostname for a site.
// Only reserved local TLDs (.local, .test, …) are allowed; see package tld.
func ValidDomain(s string) bool { return len(s) <= 253 && domainRe.MatchString(s) && tld.IsLocal(s) }

// Slugify turns an arbitrary string (e.g. a directory name) into a valid site name.
func Slugify(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	dash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 63 {
		out = strings.Trim(out[:63], "-")
	}
	if out == "" {
		out = "site"
	}
	return out
}

// Validate checks the manifest for consistency.
func (m *Manifest) Validate() error {
	if !ValidName(m.Name) {
		return errs.New(errs.InvalidInput, "invalid site name %q", m.Name).WithHint("use lowercase letters, digits and dashes")
	}
	for _, d := range append([]string{m.Domain}, m.Aliases...) {
		if !ValidDomain(d) {
			return errs.New(errs.InvalidInput, "invalid domain %q", d).WithHint("domains must end in %s", tld.List())
		}
	}
	if m.PHP != SystemVersion && !versionRe.MatchString(m.PHP) {
		return errs.New(errs.InvalidInput, "invalid php version %q", m.PHP).WithHint("use e.g. 8.3, 8.4 or system")
	}
	if m.Database.Version == "" {
		return errs.New(errs.InvalidInput, "database version is required").WithHint("use e.g. mysql:8.4 or mariadb:11.4")
	}
	if _, err := ParseDatabaseSpec(m.Database.String()); err != nil {
		return err
	}
	cleanRoot := filepath.Clean(m.WebRoot)
	if m.WebRoot == "" || filepath.IsAbs(m.WebRoot) || cleanRoot == ".." || strings.HasPrefix(cleanRoot, ".."+string(filepath.Separator)) {
		return errs.New(errs.InvalidInput, "webroot must be a relative path inside the site directory, got %q", m.WebRoot)
	}
	switch m.Multisite {
	case MultisiteNone, MultisiteSubdirectory, MultisiteSubdomain:
	default:
		return errs.New(errs.InvalidInput, "invalid multisite mode %q", m.Multisite).WithHint("use subdirectory or subdomain")
	}
	switch m.Platform {
	case PlatformWordPress, PlatformVIP:
	default:
		return errs.New(errs.InvalidInput, "invalid platform %q", m.Platform).WithHint("use \"vip\" or leave it empty")
	}
	if m.VIP != nil && m.VIP.MUPlugins != "" && !commitRe.MatchString(m.VIP.MUPlugins) {
		return errs.New(errs.InvalidInput, "invalid VIP mu-plugins commit %q", m.VIP.MUPlugins).WithHint("use a full 40-character commit SHA")
	}
	return nil
}

// ReadManifest loads wpf.json from a site directory.
func ReadManifest(dir string) (*Manifest, error) {
	m := &Manifest{}
	if err := fsutil.ReadJSON(filepath.Join(dir, ManifestFile), m); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errs.New(errs.NotFound, "no %s in %s", ManifestFile, dir)
		}
		return nil, err
	}
	if m.WebRoot == "" {
		m.WebRoot = DefaultWebRoot
	}
	// wpf.json may arrive via git; never trust it (e.g. a webroot of "../..").
	if err := m.Validate(); err != nil {
		return nil, errs.Wrap(err, errs.InvalidInput, "%s in %s", ManifestFile, dir)
	}
	return m, nil
}

// WriteManifest saves wpf.json to a site directory.
func WriteManifest(dir string, m *Manifest) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if err := fsutil.WriteJSON(filepath.Join(dir, ManifestFile), m, 0o644); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	return nil
}
