package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/daemon"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/services"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

// Result wraps a site description with non-fatal warnings.
type Result struct {
	Site     *SiteInfo `json:"site"`
	Warnings []string  `json:"warnings,omitempty"`
}

// Start starts a site (idempotent).
func (a *App) Start(ctx context.Context, query string) (*Result, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	warnings, err := a.startSite(ctx, s)
	if err != nil {
		return nil, err
	}
	return &Result{Site: a.info(ctx, s), Warnings: warnings}, nil
}

func (a *App) startSite(ctx context.Context, s *site.Site) ([]string, error) {
	var warnings []string
	p, err := a.prepare(ctx, s.Manifest)
	if err != nil {
		return nil, err
	}
	l := a.Layout(s)
	if err := services.EnsureDataDir(ctx, a.Paths, l, services.DBOptions{DB: p.db, Port: s.DBPort}, a.Logf); err != nil {
		return nil, err
	}
	if w := a.syncHosts(ctx); w != "" {
		warnings = append(warnings, w)
	}
	if _, err := a.Daemon.Ensure(ctx, a.Logf); err != nil {
		return warnings, err
	}
	st, err := a.Daemon.StartSite(ctx, s.ID)
	if err != nil {
		return warnings, err
	}
	if st.State != daemon.SiteRunning {
		return warnings, errs.New(errs.ProcessFailed, "site %s is %s", s.Name, st)
	}
	return warnings, nil
}

// ensureRunning starts a site if it is not already running (used before WP-CLI / DB work).
func (a *App) ensureRunning(ctx context.Context, s *site.Site) error {
	if state, _ := statusOf(a.statuses(ctx), s.ID); state == daemon.SiteRunning {
		return nil
	}
	a.Logf("starting %s", s.Name)
	_, err := a.startSite(ctx, s)
	return err
}

// Stop stops a site (idempotent).
func (a *App) Stop(ctx context.Context, query string) (*Result, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if _, err := a.Daemon.Status(ctx); err == nil {
		if _, err := a.Daemon.StopSite(ctx, s.ID); err != nil {
			return nil, err
		}
	}
	return &Result{Site: a.info(ctx, s)}, nil
}

// Restart restarts a site.
func (a *App) Restart(ctx context.Context, query string) (*Result, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if _, err := a.Daemon.Status(ctx); err == nil {
		if _, err := a.Daemon.StopSite(ctx, s.ID); err != nil {
			return nil, err
		}
	}
	warnings, err := a.startSite(ctx, s)
	if err != nil {
		return nil, err
	}
	return &Result{Site: a.info(ctx, s), Warnings: warnings}, nil
}

// StopAll stops every running site.
func (a *App) StopAll(ctx context.Context) ([]SiteSummary, error) {
	st, err := a.Daemon.Status(ctx)
	if err != nil {
		return a.List(ctx)
	}
	for _, s := range st.Sites {
		if s.State != daemon.SiteStopped {
			if _, err := a.Daemon.StopSite(ctx, s.ID); err != nil {
				return nil, err
			}
		}
	}
	return a.List(ctx)
}

// DeleteResult reports what Delete removed.
type DeleteResult struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Path         string   `json:"path"`
	FilesDeleted bool     `json:"files_deleted"`
	Warnings     []string `json:"warnings,omitempty"`
}

// Delete stops and unregisters a site, deleting its directory unless keepFiles is set.
func (a *App) Delete(ctx context.Context, query string, keepFiles bool) (*DeleteResult, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if _, err := a.Daemon.Status(ctx); err == nil {
		if _, err := a.Daemon.StopSite(ctx, s.ID); err != nil {
			return nil, err
		}
	}
	if err := a.Registry.Remove(ctx, s.ID); err != nil {
		return nil, err
	}
	a.reloadDaemon(ctx)
	res := &DeleteResult{ID: s.ID, Name: s.Name, Path: s.Path}
	if w := a.syncHosts(ctx); w != "" {
		res.Warnings = append(res.Warnings, w)
	}
	_ = os.RemoveAll(a.Paths.SiteRun(s.ID))
	if !keepFiles {
		// Only delete directories that are recognisably wpf sites, and never home or root.
		home, _ := os.UserHomeDir()
		if s.Path == "/" || s.Path == home || (home != "" && strings.HasPrefix(home, s.Path+string(filepath.Separator))) {
			res.Warnings = append(res.Warnings, "refused to delete "+s.Path+"; remove the site files manually")
			return res, nil
		}
		if _, err := os.Stat(filepath.Join(s.Path, site.ManifestFile)); err == nil {
			if err := os.RemoveAll(s.Path); err != nil {
				return res, errs.Wrap(err, errs.Internal, "delete %s", s.Path)
			}
			res.FilesDeleted = true
		}
	}
	return res, nil
}
