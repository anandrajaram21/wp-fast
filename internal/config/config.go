// Package config holds wpf's global, user-editable configuration (~/.wpf/config.json).
package config

import (
	"errors"
	"fmt"
	"os"
	"regexp"

	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/tld"
)

// Config is the global configuration. Zero values are replaced by defaults on load.
type Config struct {
	// TLD is the top-level domain for new sites (mysite.local).
	TLD string `json:"tld"`
	// HTTPPort and HTTPSPort are the router ports. Non-default ports appear in site URLs.
	HTTPPort  int `json:"http_port"`
	HTTPSPort int `json:"https_port"`
	// AllowLAN lets other devices on the network reach sites. Off by default: only loopback is served.
	AllowLAN bool `json:"allow_lan"`

	// Defaults for new sites.
	DefaultPHP      string `json:"default_php"`
	DefaultDatabase string `json:"default_database"` // engine:version, e.g. mysql:8.4
	DefaultHTTPS    *bool  `json:"default_https,omitempty"`

	AdminUser     string `json:"admin_user"`
	AdminPassword string `json:"admin_password"`
	AdminEmail    string `json:"admin_email"`

	// Mailpit ports (shared by all sites).
	MailSMTPPort int `json:"mail_smtp_port"`
	MailHTTPPort int `json:"mail_http_port"`

	// FirstDBPort is the first TCP port handed out to per-site database servers.
	FirstDBPort int `json:"first_db_port"`
}

// Defaults returns the built-in configuration.
func Defaults() Config {
	t := true
	return Config{
		TLD:             "local",
		HTTPPort:        80,
		HTTPSPort:       443,
		DefaultPHP:      "8.4",
		DefaultDatabase: "mysql:8.4",
		DefaultHTTPS:    &t,
		AdminUser:       "admin",
		AdminPassword:   "password",
		AdminEmail:      "admin@example.com",
		MailSMTPPort:    1025,
		MailHTTPPort:    8025,
		FirstDBPort:     10000,
	}
}

// HTTPSByDefault reports whether new sites get HTTPS.
func (c Config) HTTPSByDefault() bool { return c.DefaultHTTPS == nil || *c.DefaultHTTPS }

var tldRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// Validate checks the configuration for obvious mistakes.
func (c Config) Validate() error {
	if !tldRe.MatchString(c.TLD) || !tld.IsAllowed(c.TLD) {
		return fmt.Errorf("invalid tld %q (allowed: %s)", c.TLD, tld.List())
	}
	ports := []struct {
		name string
		port int
	}{
		{"http_port", c.HTTPPort},
		{"https_port", c.HTTPSPort},
		{"mail_smtp_port", c.MailSMTPPort},
		{"mail_http_port", c.MailHTTPPort},
		{"first_db_port", c.FirstDBPort},
	}
	seen := make(map[int]string, len(ports))
	for _, p := range ports {
		if p.port <= 0 || p.port > 65535 {
			return fmt.Errorf("invalid %s %d", p.name, p.port)
		}
		if prev, dup := seen[p.port]; dup {
			return fmt.Errorf("%s and %s cannot both use port %d", prev, p.name, p.port)
		}
		seen[p.port] = p.name
	}
	return nil
}

// Load reads the config file, applying defaults for unset fields. A missing file yields defaults.
func Load(path string) (Config, error) {
	c := Config{}
	if err := fsutil.ReadJSON(path, &c); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, err
	}
	c.applyDefaults()
	return c, c.Validate()
}

// Save validates and writes the config file with mode 0600 (it holds AdminPassword).
func Save(path string, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return fsutil.WriteJSON(path, c, 0o600)
}

func (c *Config) applyDefaults() {
	d := Defaults()
	if c.TLD == "" {
		c.TLD = d.TLD
	}
	if c.HTTPPort == 0 {
		c.HTTPPort = d.HTTPPort
	}
	if c.HTTPSPort == 0 {
		c.HTTPSPort = d.HTTPSPort
	}
	if c.DefaultPHP == "" {
		c.DefaultPHP = d.DefaultPHP
	}
	if c.DefaultDatabase == "" {
		c.DefaultDatabase = d.DefaultDatabase
	}
	if c.DefaultHTTPS == nil {
		c.DefaultHTTPS = d.DefaultHTTPS
	}
	if c.AdminUser == "" {
		c.AdminUser = d.AdminUser
	}
	if c.AdminPassword == "" {
		c.AdminPassword = d.AdminPassword
	}
	if c.AdminEmail == "" {
		c.AdminEmail = d.AdminEmail
	}
	if c.MailSMTPPort == 0 {
		c.MailSMTPPort = d.MailSMTPPort
	}
	if c.MailHTTPPort == 0 {
		c.MailHTTPPort = d.MailHTTPPort
	}
	if c.FirstDBPort == 0 {
		c.FirstDBPort = d.FirstDBPort
	}
}
