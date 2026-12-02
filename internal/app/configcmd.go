package app

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/config"
	"github.com/anandrajaram21/wp-fast/internal/errs"
)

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
func (a *App) ConfigKeys() []string {
	m, _ := a.ConfigMap()
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ConfigSet changes one global setting. Router/mail port changes restart the daemon.
func (a *App) ConfigSet(ctx context.Context, key, value string) (map[string]any, error) {
	m, err := a.ConfigMap()
	if err != nil {
		return nil, err
	}
	cur, ok := m[key]
	if !ok {
		return nil, errs.New(errs.InvalidInput, "unknown config key %q", key).WithHint("keys: %s", strings.Join(a.ConfigKeys(), ", "))
	}
	switch cur.(type) {
	case float64:
		n, err := strconv.Atoi(value)
		if err != nil {
			return nil, errs.New(errs.InvalidInput, "%s must be a number", key)
		}
		m[key] = n
	case bool:
		b, err := strconv.ParseBool(value)
		if err != nil {
			return nil, errs.New(errs.InvalidInput, "%s must be true or false", key)
		}
		m[key] = b
	default:
		m[key] = value
	}
	b, _ := json.Marshal(m)
	var next config.Config
	if err := json.Unmarshal(b, &next); err != nil {
		return nil, err
	}
	if err := next.Validate(); err != nil {
		return nil, errs.Wrap(err, errs.InvalidInput, "invalid config")
	}
	if err := config.Save(a.Paths.Config(), next); err != nil {
		return nil, err
	}
	restart := next.HTTPPort != a.Config.HTTPPort || next.HTTPSPort != a.Config.HTTPSPort ||
		next.MailHTTPPort != a.Config.MailHTTPPort || next.MailSMTPPort != a.Config.MailSMTPPort ||
		next.AllowLAN != a.Config.AllowLAN || next.TLD != a.Config.TLD
	a.Config = next
	if restart {
		if _, err := a.Daemon.Status(ctx); err == nil {
			a.Logf("restarting daemon to apply %s", key)
			if err := a.Daemon.Shutdown(ctx, true); err != nil {
				return nil, err
			}
			if _, err := a.Daemon.Ensure(ctx, a.Logf); err != nil {
				return nil, err
			}
		}
	}
	return a.ConfigMap()
}
