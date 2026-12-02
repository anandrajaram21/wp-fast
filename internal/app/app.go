// Package app is wpf's service layer. Every user-facing operation lives here; the CLI and the
// MCP server are thin adapters that parse input, call App, and render the result.
package app

import (
	"context"
	"os"
	"sync"

	"github.com/anandrajaram21/wp-fast/internal/certs"
	"github.com/anandrajaram21/wp-fast/internal/config"
	"github.com/anandrajaram21/wp-fast/internal/daemon"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/hosts"
	"github.com/anandrajaram21/wp-fast/internal/output"
	"github.com/anandrajaram21/wp-fast/internal/paths"
	"github.com/anandrajaram21/wp-fast/internal/runtime"
	"github.com/anandrajaram21/wp-fast/internal/services"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

// App wires together wpf's components.
type App struct {
	Paths    paths.Paths
	Config   config.Config
	Registry *site.Registry
	Runtimes *runtime.Manager
	Daemon   *daemon.Client
	URLs     site.URLs
	Logf     output.Logf
	// Interactive allows prompts (sudo password, confirmations). False for agents/MCP.
	Interactive bool
	Cwd         string
}

// Options configures New.
type Options struct {
	Logf        output.Logf
	Interactive bool
}

// New loads configuration and returns an App.
func New(o Options) (*App, error) {
	p, err := paths.Default()
	if err != nil {
		return nil, err
	}
	if err := p.Ensure(); err != nil {
		return nil, err
	}
	cfg, err := config.Load(p.Config())
	if err != nil {
		return nil, errs.Wrap(err, errs.InvalidInput, "load %s", p.Config())
	}
	logf := o.Logf
	if logf == nil {
		logf = output.Discard
	}
	cwd, _ := os.Getwd()
	return &App{
		Paths:       p,
		Config:      cfg,
		Registry:    site.NewRegistry(p.Registry()),
		Runtimes:    runtime.NewManager(p, logf),
		Daemon:      daemon.NewClient(p),
		URLs:        site.NewURLs(cfg.HTTPPort, cfg.HTTPSPort),
		Logf:        logf,
		Interactive: o.Interactive,
		Cwd:         cwd,
	}, nil
}

// Site resolves a site by name/domain/id/path; "" means the site containing the working directory.
func (a *App) Site(query string) (*site.Site, error) {
	e, err := a.Registry.Find(query, a.Cwd)
	if err != nil {
		return nil, err
	}
	return site.Load(e)
}

// Layout returns the runtime layout for a site.
func (a *App) Layout(s *site.Site) services.Layout { return services.NewLayout(a.Paths, s) }

// MailpitHost is the hostname of the mail UI.
func (a *App) MailpitHost() string { return daemon.MailpitHost(a.Config) }

// MailURL is the URL of the mail UI.
func (a *App) MailURL() string { return a.URLs.ForDomain(a.MailpitHost(), true) }

// prepared holds the runtimes a site needs.
type prepared struct {
	php     *runtime.PHP
	db      *runtime.Database
	mailpit string
	wpcli   string
}

// prepare installs every runtime a site needs, downloading in parallel.
func (a *App) prepare(ctx context.Context, m *site.Manifest) (*prepared, error) {
	var (
		p    prepared
		wg   sync.WaitGroup
		mu   sync.Mutex
		errl []error
	)
	run := func(f func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f(); err != nil {
				mu.Lock()
				errl = append(errl, err)
				mu.Unlock()
			}
		}()
	}
	run(func() (err error) { p.php, err = a.Runtimes.PHP(ctx, m.PHP); return })
	run(func() (err error) { p.db, err = a.Runtimes.Database(ctx, m.Database); return })
	run(func() (err error) { p.mailpit, err = a.Runtimes.Mailpit(ctx); return })
	run(func() (err error) { p.wpcli, err = a.Runtimes.WPCLI(ctx); return })
	run(func() error { return a.ensureCA() })
	wg.Wait()
	if len(errl) > 0 {
		return nil, errl[0]
	}
	return &p, nil
}

// ensureCA creates the local CA and PHP's CA bundle if missing (trusting it is `wpf setup`'s job).
func (a *App) ensureCA() error {
	ca, created, err := certs.LoadOrCreate(a.Paths.CADir())
	if err != nil {
		return err
	}
	if created || !fileExists(a.Paths.CABundle()) {
		return certs.WriteBundle(ca, a.Paths.CABundle())
	}
	return nil
}

func (a *App) phpOptions(s *site.Site, p *prepared) services.PHPOptions {
	l := a.Layout(s)
	return services.PHPOptions{
		PHP:        p.php,
		CABundle:   a.Paths.CABundle(),
		MailpitBin: p.mailpit,
		SMTPPort:   a.Config.MailSMTPPort,
		Env:        services.SiteEnv(l, a.URLs.Home(s)),
	}
}

// allHostnames returns every hostname that should resolve locally.
func (a *App) allHostnames() ([]string, error) {
	entries, err := a.Registry.List()
	if err != nil {
		return nil, err
	}
	names := []string{a.MailpitHost()}
	for _, e := range entries {
		s, err := site.Load(e)
		if err != nil {
			continue
		}
		names = append(names, s.Hostnames()...)
	}
	return names, nil
}

// syncHosts updates /etc/hosts. Failure is returned as a warning string rather than an error:
// sites still work through the router, only name resolution is missing.
func (a *App) syncHosts(ctx context.Context) string {
	names, err := a.allHostnames()
	if err != nil {
		return err.Error()
	}
	m := &hosts.Manager{File: hosts.DefaultFile, HelperPath: hosts.DefaultHelperPath, Interactive: a.Interactive}
	if _, err := m.Sync(ctx, names); err != nil {
		e := errs.As(err)
		if e.Hint != "" {
			return e.Message + " (" + e.Hint + ")"
		}
		return e.Message
	}
	return ""
}

// reloadDaemon tells a running daemon to re-read the registry (no-op if it is not running).
func (a *App) reloadDaemon(ctx context.Context) {
	_ = a.Daemon.Reload(ctx)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
