package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/daemon"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/wp"
)

// SetOptions changes site settings. Nil fields are left unchanged.
type SetOptions struct {
	PHP      *string   `json:"php,omitempty"`
	Domain   *string   `json:"domain,omitempty"`
	HTTPS    *bool     `json:"https,omitempty"`
	Database *string   `json:"database,omitempty"`
	Aliases  *[]string `json:"aliases,omitempty"`
	// VIP turns WordPress VIP mode on or off.
	VIP *bool `json:"vip,omitempty"`
	// VIPRepo links a VIP application repository into wp-content (implies VIP on).
	VIPRepo *string `json:"vip_repo,omitempty"`
	// VIPMUPlugins re-pins VIP's mu-plugins to a branch, tag or commit (implies VIP on).
	VIPMUPlugins *string `json:"vip_mu_plugins,omitempty"`
}

func (o SetOptions) changesVIP() bool {
	return o.VIP != nil || o.VIPRepo != nil || o.VIPMUPlugins != nil
}

func (o SetOptions) changesBase() bool {
	return o.PHP != nil || o.Domain != nil || o.HTTPS != nil || o.Database != nil || o.Aliases != nil
}

// Set changes a site's PHP version, domain, HTTPS, database engine or VIP mode, migrating data and URLs.
func (a *App) Set(ctx context.Context, query string, o SetOptions) (*Result, error) {
	if !o.changesBase() && !o.changesVIP() {
		return nil, errs.New(errs.Usage, "nothing to change").WithHint("pass one or more of --php, --domain, --https, --db, --alias, --vip, --vip-repo, --vip-mu-plugins (MCP: php, domain, https, db, aliases, vip, vip_repo, vip_mu_plugins)")
	}
	if o.VIP != nil && !*o.VIP && (o.VIPRepo != nil || o.VIPMUPlugins != nil) {
		return nil, errs.New(errs.Usage, "--vip off cannot be combined with --vip-repo or --vip-mu-plugins")
	}
	if !o.changesVIP() {
		return a.setBase(ctx, query, o)
	}
	var warnings []string
	if o.changesBase() {
		res, err := a.setBase(ctx, query, o)
		if err != nil {
			return nil, err
		}
		warnings = res.Warnings
		if q := res.Site; q != nil {
			query = q.ID
		}
	}
	res, err := a.setVIP(ctx, query, o)
	if err != nil {
		return nil, err
	}
	res.Warnings = append(warnings, res.Warnings...)
	return res, nil
}

// setVIP turns VIP mode on or off, links a VIP repository, or re-pins the VIP mu-plugins.
func (a *App) setVIP(ctx context.Context, query string, o SetOptions) (*Result, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	enable := o.VIP == nil || *o.VIP
	if !enable && !s.Manifest.IsVIP() {
		return &Result{Site: a.info(ctx, s)}, nil
	}
	old := *s.Manifest
	if old.VIP != nil {
		v := *old.VIP
		old.VIP = &v
	}
	var warnings []string
	if enable {
		repo := ""
		if o.VIPRepo != nil {
			repo = *o.VIPRepo
		}
		plan, err := a.planVIP(s.WebRoot(), repo)
		if err != nil {
			return nil, err
		}
		ref := ""
		if o.VIPMUPlugins != nil {
			if ref = *o.VIPMUPlugins; ref == "" {
				ref = "master"
			}
		}
		m := *s.Manifest
		if m.VIP != nil {
			v := *m.VIP
			m.VIP = &v
		}
		w, err := a.applyVIP(ctx, s.Path, &m, plan, ref)
		warnings = append(warnings, w...)
		if err != nil {
			return nil, err
		}
		s.Manifest = &m
	} else {
		w, err := a.disableVIP(ctx, s)
		warnings = append(warnings, w...)
		if err != nil {
			return nil, err
		}
	}
	if err := site.WriteManifest(s.Path, s.Manifest); err != nil {
		return nil, err
	}
	// PHP revalidates changed files on every request, but restart a running site so long-lived
	// workers drop any state from the old mu-plugins.
	if st, ok := a.statuses(ctx)[s.ID]; ok && st.State != daemon.SiteStopped && !manifestVIPEqual(&old, s.Manifest) {
		if _, err := a.Daemon.StopSite(ctx, s.ID); err != nil {
			return nil, err
		}
		w, err := a.startSite(ctx, s)
		warnings = append(warnings, w...)
		if err != nil {
			return nil, err
		}
	}
	return &Result{Site: a.info(ctx, s), Warnings: warnings}, nil
}

func manifestVIPEqual(a, b *site.Manifest) bool {
	if a.Platform != b.Platform || (a.VIP == nil) != (b.VIP == nil) {
		return false
	}
	return a.VIP == nil || *a.VIP == *b.VIP
}

// setBase changes a site's PHP version, domain, HTTPS or database engine, migrating data and URLs.
func (a *App) setBase(ctx context.Context, query string, o SetOptions) (*Result, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	old := *s.Manifest
	m := *s.Manifest
	if o.PHP != nil {
		m.PHP = *o.PHP
	}
	if o.Domain != nil {
		m.Domain = *o.Domain
	}
	if o.HTTPS != nil {
		m.HTTPS = *o.HTTPS
	}
	if o.Aliases != nil {
		m.Aliases = slices.Clone(*o.Aliases)
	}
	dbChanged := false
	if o.Database != nil {
		spec, err := site.ParseDatabaseSpec(*o.Database)
		if err != nil {
			return nil, err
		}
		dbChanged = spec != m.Database
		m.Database = spec
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	if err := validateVersions(&m); err != nil {
		return nil, err
	}
	// Idempotent no-op: avoid stopping/restarting when nothing actually changed.
	if old.PHP == m.PHP && old.Domain == m.Domain && old.HTTPS == m.HTTPS && old.Database == m.Database && slices.Equal(old.Aliases, m.Aliases) {
		return &Result{Site: a.info(ctx, s)}, nil
	}
	// Pre-flight domain conflict check before stopping the site or moving database files aside.
	if old.Domain != m.Domain {
		entries, err := a.Registry.List()
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.ID != s.ID && e.Domain == m.Domain {
				return nil, errs.New(errs.Conflict, "domain %s is already used by site %q", m.Domain, e.Name).WithHint("pick another domain with --domain")
			}
		}
	}
	// Ensure the new runtimes are available before touching anything.
	nextPrepared, err := a.prepare(ctx, &m)
	if err != nil {
		return nil, err
	}

	wasRunning := false
	if st, ok := a.statuses(ctx)[s.ID]; ok && st.State != daemon.SiteStopped {
		wasRunning = true
	}
	urlChanged := old.Domain != m.Domain || old.HTTPS != m.HTTPS
	oldURL := a.URLs.Home(s)

	var dump, backup string
	stamp := time.Now().UTC().Format("20060102-150405.000000000")
	if dbChanged {
		a.Logf("exporting database for engine migration")
		if err := a.ensureRunning(ctx, s); err != nil {
			return nil, err
		}
		oldPrepared, err := a.prepare(ctx, s.Manifest)
		if err != nil {
			return nil, err
		}
		dump = filepath.Join(s.SQLDir(), "pre-migration-"+stamp+".sql")
		if _, err := a.dump(ctx, s, oldPrepared, dump, nil); err != nil {
			return nil, err
		}
	}
	if wasRunning || dbChanged {
		if _, err := a.Daemon.StopSite(ctx, s.ID); err != nil {
			return nil, err
		}
	}
	if dbChanged {
		backup = s.DataDir() + ".bak-" + stamp
		if err := os.Rename(s.DataDir(), backup); err != nil {
			return nil, errs.Wrap(err, errs.Internal, "move old database files aside")
		}
		a.Logf("previous database files kept at %s", backup)
	}

	rollback := func(cause error) (*Result, error) {
		_, _ = a.Daemon.StopSite(context.Background(), s.ID)
		_ = site.WriteManifest(s.Path, &old)
		s.Manifest = &old
		if old.Domain != m.Domain {
			s.Domain = old.Domain
			_ = a.Registry.Put(context.Background(), s.Entry)
		}
		if backup != "" {
			_ = os.RemoveAll(s.DataDir())
			if rerr := os.Rename(backup, s.DataDir()); rerr != nil {
				return nil, errs.As(cause).WithHint("rollback failed; backup database files are at %s and SQL dump at %s", backup, dump)
			}
		}
		a.reloadDaemon(context.Background())
		return nil, cause
	}

	if err := site.WriteManifest(s.Path, &m); err != nil {
		return rollback(err)
	}
	s.Manifest = &m
	if old.Domain != m.Domain {
		s.Domain = m.Domain
		if err := a.Registry.Put(ctx, s.Entry); err != nil {
			return rollback(err)
		}
	}
	a.reloadDaemon(ctx)

	res := &Result{}
	needsRun := wasRunning || dbChanged || urlChanged
	if needsRun {
		w, err := a.startSite(ctx, s)
		res.Warnings = append(res.Warnings, w...)
		if err != nil {
			return rollback(err)
		}
	} else if w := a.syncHosts(ctx); w != "" {
		res.Warnings = append(res.Warnings, w)
	}
	if dbChanged {
		if err := a.importSQL(ctx, s, nextPrepared, dump, nil); err != nil {
			return rollback(errs.As(err).WithHint("database migration failed; SQL dump kept at %s", dump))
		}
	}
	if urlChanged {
		if s.Manifest.Multisite != "" && old.Domain != m.Domain {
			if cfgPath := wp.ConfigPath(s.WebRoot()); cfgPath != "" {
				if err := wp.UpdateMultisiteDomain(cfgPath, m.Domain); err != nil {
					res.Warnings = append(res.Warnings, "update multisite domain: "+err.Error())
				}
			}
		}
		cli, err := a.wpCLI(ctx, s, nextPrepared)
		if err != nil {
			return nil, err
		}
		if _, err := a.searchReplace(ctx, cli, s, oldURL, a.URLs.Home(s)); err != nil {
			res.Warnings = append(res.Warnings, "URL rewrite failed: "+err.Error())
		}
		a.refreshManagedAgentsMD(s, oldURL)
	}
	if needsRun && !wasRunning {
		if _, err := a.Daemon.StopSite(ctx, s.ID); err != nil {
			res.Warnings = append(res.Warnings, "stop: "+err.Error())
		}
	}
	res.Site = a.info(ctx, s)
	return res, nil
}
