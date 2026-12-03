// Package app is wpf's service layer. Every user-facing operation lives here; the CLI and the
// MCP server are thin adapters that parse input, call App, and render the result.
package app

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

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

	httpClient *http.Client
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
		httpClient:  &http.Client{Timeout: 10 * time.Second},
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
// The first error cancels sibling downloads promptly.
func (a *App) prepare(ctx context.Context, m *site.Manifest) (*prepared, error) {
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		p        prepared
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	run := func(f func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f(); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
					cancel()
				}
				mu.Unlock()
			}
		}()
	}
	run(func() (err error) { p.php, err = a.Runtimes.PHP(pctx, m.PHP); return })
	run(func() (err error) { p.db, err = a.Runtimes.Database(pctx, m.Database); return })
	run(func() (err error) { p.mailpit, err = a.Runtimes.Mailpit(pctx); return })
	run(func() (err error) { p.wpcli, err = a.Runtimes.WPCLI(pctx); return })
	run(func() error { return a.ensureCA() })
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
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
	m := hosts.FromEnv(a.Interactive)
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

// RuntimeListResult describes installed and selectable runtimes.
type RuntimeListResult struct {
	Installed []runtime.Installed `json:"installed"`
	Available map[string][]string `json:"available"`
}

// RuntimesList returns all installed managed runtimes and available selectable versions.
func (a *App) RuntimesList() (*RuntimeListResult, error) {
	installed, err := a.Runtimes.List()
	if err != nil {
		return nil, err
	}
	if installed == nil {
		installed = []runtime.Installed{}
	}
	return &RuntimeListResult{
		Installed: installed,
		Available: map[string][]string{
			"php":     runtime.Available(runtime.KindPHP),
			"mysql":   runtime.Available(runtime.KindMySQL),
			"mariadb": runtime.Available(runtime.KindMariaDB),
			"mailpit": runtime.Available(runtime.KindMailpit),
			"wp-cli":  runtime.Available(runtime.KindWPCLI),
		},
	}, nil
}

// RuntimeInstall installs a runtime component (php, mysql, mariadb, mailpit, wp-cli, vip-mu-plugins).
func (a *App) RuntimeInstall(ctx context.Context, kind, version string) (any, error) {
	switch runtime.Kind(kind) {
	case runtime.KindPHP:
		if version == "" {
			version = a.Config.DefaultPHP
		}
		return a.Runtimes.PHP(ctx, version)
	case runtime.KindMySQL, runtime.KindMariaDB:
		specStr := kind
		if version != "" {
			specStr += ":" + version
		}
		spec, err := site.ParseDatabaseSpec(specStr)
		if err != nil {
			return nil, err
		}
		return a.Runtimes.Database(ctx, spec)
	case runtime.KindMailpit:
		if version != "" {
			return nil, errs.New(errs.InvalidInput, "mailpit uses a pinned version; omit version argument")
		}
		return a.Runtimes.Mailpit(ctx)
	case runtime.KindWPCLI:
		if version != "" {
			return nil, errs.New(errs.InvalidInput, "wp-cli uses a pinned version; omit version argument")
		}
		return a.Runtimes.WPCLI(ctx)
	case runtime.KindVIPMUPlugins:
		dir, sha, err := a.Runtimes.VIPMUPlugins(ctx, version)
		if err != nil {
			return nil, err
		}
		return runtime.Installed{Kind: runtime.KindVIPMUPlugins, Version: sha, Path: dir}, nil
	default:
		return nil, errs.New(errs.InvalidInput, "unknown runtime %q", kind).WithHint("use php, mysql, mariadb, mailpit, wp-cli or vip-mu-plugins")
	}
}

// RuntimeRemove removes a downloaded runtime version.
func (a *App) RuntimeRemove(ctx context.Context, kind, version string) error {
	return a.Runtimes.Remove(ctx, runtime.Kind(kind), version)
}

// DaemonStatusResult reports daemon state (never failing when stopped).
type DaemonStatusResult struct {
	Running bool           `json:"running"`
	Status  *daemon.Status `json:"status,omitempty"`
}

// DaemonStatus returns whether the daemon is running along with its live status.
func (a *App) DaemonStatus(ctx context.Context) (*DaemonStatusResult, error) {
	st, err := a.Daemon.Status(ctx)
	if err != nil {
		if errs.Is(err, errs.Unavailable) {
			return &DaemonStatusResult{Running: false}, nil
		}
		return nil, err
	}
	return &DaemonStatusResult{Running: true, Status: st}, nil
}

// DaemonStop stops the daemon (idempotent when already stopped).
func (a *App) DaemonStop(ctx context.Context) (bool, error) {
	if _, err := a.Daemon.Status(ctx); err != nil {
		if errs.Is(err, errs.Unavailable) {
			return false, nil
		}
		return false, err
	}
	if err := a.Daemon.Shutdown(ctx, false); err != nil {
		return false, err
	}
	return true, nil
}

// DaemonRestart restarts the daemon while preserving running sites.
func (a *App) DaemonRestart(ctx context.Context) (*daemon.Status, error) {
	if _, err := a.Daemon.Status(ctx); err == nil {
		if err := a.Daemon.Shutdown(ctx, true); err != nil {
			return nil, err
		}
	} else if !errs.Is(err, errs.Unavailable) {
		return nil, err
	}
	return a.Daemon.Ensure(ctx, a.Logf)
}

// InstallMCPClaude registers `wpf mcp` with Claude Code in user scope.
func (a *App) InstallMCPClaude(ctx context.Context) (string, error) {
	claude, err := exec.LookPath("claude")
	if err != nil {
		return "", errs.New(errs.NotFound, "`claude` CLI not found on PATH").WithHint("run `wpf mcp config` for manual setup snippets")
	}
	cmd := exec.CommandContext(ctx, claude, "mcp", "add", "--scope", "user", "wpf", "--", "wpf", "mcp")
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(msg), "already exists") {
			return "already registered", nil
		}
		return "", errs.Wrap(err, errs.ProcessFailed, "claude mcp add: %s", msg)
	}
	return strings.TrimSpace(string(out)), nil
}

// expandPath expands a leading ~/ and resolves relative paths against a.Cwd.
func (a *App) expandPath(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(a.Cwd, p)
	}
	return filepath.Clean(p)
}

// canonicalPath resolves symlinks on p, or on the longest existing ancestor when p does not yet exist.
func canonicalPath(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	// Walk upward until an ancestor exists, resolve symlinks there, and re-append tail.
	var tail []string
	cur := p
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, r)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
