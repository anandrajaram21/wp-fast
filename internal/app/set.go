package app

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/daemon"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

// SetOptions changes site settings. Nil fields are left unchanged.
type SetOptions struct {
	PHP      *string   `json:"php,omitempty"`
	Domain   *string   `json:"domain,omitempty"`
	HTTPS    *bool     `json:"https,omitempty"`
	Database *string   `json:"database,omitempty"`
	Aliases  *[]string `json:"aliases,omitempty"`
}

// Set changes a site's PHP version, domain, HTTPS or database engine, migrating data and URLs.
func (a *App) Set(ctx context.Context, query string, o SetOptions) (*Result, error) {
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
		m.Aliases = *o.Aliases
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
	// Ensure the new runtimes are available before touching anything.
	if _, err := a.prepare(ctx, &m); err != nil {
		return nil, err
	}

	wasRunning := false
	if st, ok := a.statuses(ctx)[s.ID]; ok && st.State != daemon.SiteStopped {
		wasRunning = true
	}
	urlChanged := old.Domain != m.Domain || old.HTTPS != m.HTTPS
	oldURL := a.URLs.Home(s)

	var dump string
	if dbChanged {
		a.Logf("exporting database for engine migration")
		if err := a.ensureRunning(ctx, s); err != nil {
			return nil, err
		}
		p, err := a.prepare(ctx, s.Manifest)
		if err != nil {
			return nil, err
		}
		dump = filepath.Join(s.SQLDir(), "pre-migration-"+time.Now().Format("20060102-150405")+".sql")
		if _, err := a.dump(ctx, s, p, dump, nil); err != nil {
			return nil, err
		}
	}
	if wasRunning || dbChanged {
		if _, err := a.Daemon.StopSite(ctx, s.ID); err != nil {
			return nil, err
		}
	}
	if dbChanged {
		backup := s.DataDir() + ".bak-" + time.Now().Format("20060102-150405")
		if err := os.Rename(s.DataDir(), backup); err != nil {
			return nil, errs.Wrap(err, errs.Internal, "move old database files aside")
		}
		a.Logf("previous database files kept at %s", backup)
	}

	if err := site.WriteManifest(s.Path, &m); err != nil {
		return nil, err
	}
	s.Manifest = &m
	if old.Domain != m.Domain || old.Name != m.Name {
		s.Domain = m.Domain
		if err := a.Registry.Put(ctx, s.Entry); err != nil {
			return nil, err
		}
	}
	a.reloadDaemon(ctx)

	res := &Result{}
	needsRun := wasRunning || dbChanged || urlChanged
	if needsRun {
		w, err := a.startSite(ctx, s)
		res.Warnings = append(res.Warnings, w...)
		if err != nil {
			return nil, err
		}
	} else if w := a.syncHosts(ctx); w != "" {
		res.Warnings = append(res.Warnings, w)
	}
	if dbChanged {
		p, err := a.prepare(ctx, &m)
		if err != nil {
			return nil, err
		}
		if err := a.importSQL(ctx, s, p, dump); err != nil {
			return nil, err
		}
	}
	if urlChanged {
		cli, err := a.wpCLI(ctx, s, nil)
		if err != nil {
			return nil, err
		}
		if _, err := a.searchReplace(ctx, cli, s, oldURL, a.URLs.Home(s)); err != nil {
			res.Warnings = append(res.Warnings, "URL rewrite failed: "+err.Error())
		}
	}
	if needsRun && !wasRunning {
		_, _ = a.Daemon.StopSite(ctx, s.ID)
	}
	res.Site = a.info(ctx, s)
	return res, nil
}
