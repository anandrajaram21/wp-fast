package app

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/config"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/runtime"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

var configKeys = []string{
	"admin_email",
	"admin_password",
	"admin_user",
	"allow_lan",
	"default_database",
	"default_https",
	"default_php",
	"first_db_port",
	"http_port",
	"https_port",
	"mail_http_port",
	"mail_smtp_port",
	"tld",
}

// ConfigMap returns the effective global configuration as key/value pairs.
func (a *App) ConfigMap() (map[string]any, error) {
	b, err := json.Marshal(a.Config)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	return m, json.Unmarshal(b, &m)
}

// ConfigKeys lists settable keys.
func (a *App) ConfigKeys() []string { return slices.Clone(configKeys) }

// ConfigSet changes one global setting. Router/mail port changes restart the daemon.
func (a *App) ConfigSet(ctx context.Context, key, value string) (map[string]any, error) {
	prev := a.Config
	next := a.Config
	parseInt := func() (int, error) {
		n, err := strconv.Atoi(value)
		if err != nil {
			return 0, errs.New(errs.InvalidInput, "%s must be a number", key).WithHint("pass an integer port number, e.g. 8443")
		}
		return n, nil
	}
	parseBool := func() (bool, error) {
		b, err := strconv.ParseBool(value)
		if err != nil {
			return false, errs.New(errs.InvalidInput, "%s must be true or false", key).WithHint("use true or false")
		}
		return b, nil
	}

	var err error
	switch key {
	case "tld":
		next.TLD = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(value), "."))
	case "http_port":
		if next.HTTPPort, err = parseInt(); err != nil {
			return nil, err
		}
	case "https_port":
		if next.HTTPSPort, err = parseInt(); err != nil {
			return nil, err
		}
	case "allow_lan":
		if next.AllowLAN, err = parseBool(); err != nil {
			return nil, err
		}
	case "default_php":
		if _, err := runtime.ResolveVersion(runtime.KindPHP, value); err != nil {
			return nil, err
		}
		next.DefaultPHP = value
	case "default_database":
		spec, err := site.ParseDatabaseSpec(value)
		if err != nil {
			return nil, err
		}
		if _, err := runtime.ResolveVersion(runtime.Kind(spec.Engine), spec.Version); err != nil {
			return nil, err
		}
		next.DefaultDatabase = spec.String()
	case "default_https":
		b, err := parseBool()
		if err != nil {
			return nil, err
		}
		next.DefaultHTTPS = &b
	case "admin_user":
		next.AdminUser = value
	case "admin_password":
		next.AdminPassword = value
	case "admin_email":
		next.AdminEmail = value
	case "mail_smtp_port":
		if next.MailSMTPPort, err = parseInt(); err != nil {
			return nil, err
		}
	case "mail_http_port":
		if next.MailHTTPPort, err = parseInt(); err != nil {
			return nil, err
		}
	case "first_db_port":
		if next.FirstDBPort, err = parseInt(); err != nil {
			return nil, err
		}
	default:
		return nil, errs.New(errs.InvalidInput, "unknown config key %q", key).WithHint("keys: %s", strings.Join(a.ConfigKeys(), ", "))
	}

	if err := next.Validate(); err != nil {
		return nil, errs.Wrap(err, errs.InvalidInput, "invalid config")
	}
	if err := config.Save(a.Paths.Config(), next); err != nil {
		return nil, err
	}
	restart := next.HTTPPort != prev.HTTPPort || next.HTTPSPort != prev.HTTPSPort ||
		next.MailHTTPPort != prev.MailHTTPPort || next.MailSMTPPort != prev.MailSMTPPort ||
		next.AllowLAN != prev.AllowLAN || next.TLD != prev.TLD
	a.Config = next
	a.URLs = site.NewURLs(next.HTTPPort, next.HTTPSPort)

	if next.TLD != prev.TLD {
		if w := a.syncHosts(ctx); w != "" {
			a.Logf("warning: %s", w)
		}
	}
	if restart {
		if _, err := a.Daemon.Status(ctx); err == nil {
			a.Logf("restarting daemon to apply %s", key)
			if err := a.Daemon.Shutdown(ctx, true); err != nil {
				return nil, err
			}
			if _, err := a.Daemon.Ensure(ctx, a.Logf); err != nil {
				// Roll back config and restore daemon on failure (e.g. chosen port in use).
				_ = config.Save(a.Paths.Config(), prev)
				a.Config = prev
				a.URLs = site.NewURLs(prev.HTTPPort, prev.HTTPSPort)
				_, _ = a.Daemon.Ensure(context.Background(), a.Logf)
				return nil, err
			}
		} else if !errs.Is(err, errs.Unavailable) {
			return nil, err
		}
	}
	return a.ConfigMap()
}
