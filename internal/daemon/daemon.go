package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/buildinfo"
	"github.com/anandrajaram21/wp-fast/internal/certs"
	"github.com/anandrajaram21/wp-fast/internal/config"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/paths"
	"github.com/anandrajaram21/wp-fast/internal/router"
	"github.com/anandrajaram21/wp-fast/internal/runtime"
	"github.com/anandrajaram21/wp-fast/internal/services"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/supervisor"
	"github.com/anandrajaram21/wp-fast/internal/wp"
)

// Daemon is the long-running wpf background process.
type Daemon struct {
	paths   paths.Paths
	cfg     config.Config
	reg     *site.Registry
	rt      *runtime.Manager
	sup     *supervisor.Supervisor
	router  *router.Server
	ca      *certs.Authority
	logger  *log.Logger
	started time.Time
	// exe and exeMod identify the binary this daemon was started from (captured at startup,
	// so a rebuilt binary on disk is detected as a different version).
	exe    string
	exeMod int64

	mu      sync.Mutex      // guards desired, errors and route updates
	desired map[string]bool // site ids that should be running
	errors  map[string]string
	logs    *logFiles

	siteMu    sync.Mutex             // guards siteLocks
	siteLocks map[string]*sync.Mutex // serializes lifecycle operations per site

	shutdown  chan bool // value: keep state
	keepState bool
}

// Run starts the daemon and blocks until it is told to stop.
func Run(ctx context.Context, p paths.Paths) (err error) {
	defer func() {
		if err != nil {
			writeStartupError(p, err)
		}
	}()
	if err := p.Ensure(); err != nil {
		return err
	}
	_ = os.Remove(startupErrorPath(p))
	lock, err := fsutil.AcquireLock(ctxTimeout(ctx, 2*time.Second), filepath.Join(p.Locks(), "daemon.lock"))
	if err != nil {
		return errs.New(errs.Conflict, "another wpf daemon is already running")
	}
	defer lock.Release()

	cfg, err := config.Load(p.Config())
	if err != nil {
		return err
	}
	logger := log.New(os.Stderr, "wpfd ", log.LstdFlags)
	d := &Daemon{
		paths:     p,
		cfg:       cfg,
		reg:       site.NewRegistry(p.Registry()),
		rt:        runtime.NewManager(p, logger.Printf),
		sup:       supervisor.New(logger.Printf),
		logger:    logger,
		started:   time.Now(),
		desired:   map[string]bool{},
		errors:    map[string]string{},
		siteLocks: map[string]*sync.Mutex{},
		logs:      newLogFiles(),
		shutdown:  make(chan bool, 1),
	}
	d.rt.Offline = true
	d.exe, d.exeMod = exeIdentity()
	d.cleanupStale()

	ca, _, err := certs.LoadOrCreate(p.CADir())
	if err != nil {
		return fmt.Errorf("load local CA: %w", err)
	}
	d.ca = ca
	if !fsutil.Exists(p.CABundle()) {
		if err := certs.WriteBundle(ca, p.CABundle()); err != nil {
			logger.Printf("write CA bundle: %v", err)
		}
	}

	d.router = router.New(router.Config{
		HTTPAddr:  fmt.Sprintf(":%d", cfg.HTTPPort),
		HTTPSAddr: fmt.Sprintf(":%d", cfg.HTTPSPort),
		HTTPPort:  cfg.HTTPPort,
		HTTPSPort: cfg.HTTPSPort,
		AllowLAN:  cfg.AllowLAN,
		Issue:     ca.Issue,
		Logf:      logger.Printf,
	})
	d.refreshRoutes()
	if err := d.router.Start(); err != nil {
		return err
	}

	sock := p.DaemonSocket()
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		_ = d.router.Shutdown(context.Background())
		return fmt.Errorf("listen on %s: %w", sock, err)
	}
	_ = os.Chmod(sock, 0o600)
	api := &http.Server{Handler: d.api(), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = api.Serve(ln) }()
	_ = os.WriteFile(p.DaemonPID(), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o644)
	logger.Printf("started %s (pid %d), http :%d, https :%d", buildinfo.String(), os.Getpid(), cfg.HTTPPort, cfg.HTTPSPort)

	go d.restore()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-ctx.Done():
		d.keepState = true
	case <-sigs:
		d.keepState = true // OS shutdown / launchd stop: bring sites back next time
	case keep := <-d.shutdown:
		d.keepState = keep
	}

	logger.Printf("shutting down")
	// Give in-flight HTTP requests a short grace period, then stop processes with their own
	// budget so slow requests can never force a SIGKILL of a database server.
	httpCtx, cancelHTTP := context.WithTimeout(context.Background(), 5*time.Second)
	_ = api.Shutdown(httpCtx)
	_ = d.router.Shutdown(httpCtx)
	cancelHTTP()
	d.sup.StopPrefix(context.Background(), "")
	if !d.keepState {
		d.mu.Lock()
		d.desired = map[string]bool{}
		d.saveState()
		d.mu.Unlock()
	}
	d.logs.closeAll()
	_ = os.Remove(sock)
	_ = os.Remove(p.DaemonPID())
	return nil
}

func ctxTimeout(parent context.Context, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(parent, d)
	go func() { <-ctx.Done(); cancel() }()
	return ctx
}

// cleanupStale kills processes left behind by a daemon that crashed or was killed.
func (d *Daemon) cleanupStale() {
	supervisor.KillStale(filepath.Join(d.paths.Run(), "mailpit.pid"), "mailpit")
	entries, _ := os.ReadDir(d.paths.Run())
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(d.paths.Run(), e.Name())
		supervisor.KillStale(filepath.Join(dir, "php-fpm.pid"), "php-fpm")
		supervisor.KillStale(filepath.Join(dir, "mysqld.pid"), "mysqld", "mariadbd")
	}
}

func (d *Daemon) restore() {
	var st persistedState
	if err := fsutil.ReadJSON(d.paths.DaemonState(), &st); err != nil {
		return
	}
	var wg sync.WaitGroup
	for _, id := range st.Running {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if _, err := d.startSite(context.Background(), id); err != nil {
				d.logger.Printf("restore site %s: %v", id, err)
			}
		}(id)
	}
	wg.Wait()
}

// lockSite serializes lifecycle operations on one site while letting different sites
// start and stop in parallel. It returns the unlock function.
func (d *Daemon) lockSite(id string) func() {
	d.siteMu.Lock()
	l, ok := d.siteLocks[id]
	if !ok {
		l = &sync.Mutex{}
		d.siteLocks[id] = l
	}
	d.siteMu.Unlock()
	l.Lock()
	return l.Unlock
}

func (d *Daemon) saveState() {
	ids := make([]string, 0, len(d.desired))
	for id := range d.desired {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if err := fsutil.WriteJSON(d.paths.DaemonState(), persistedState{Running: ids}, 0o644); err != nil {
		d.logger.Printf("save state: %v", err)
	}
}

func (d *Daemon) loadSite(id string) (*site.Site, error) {
	entries, err := d.reg.List()
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.ID == id {
			return site.Load(e)
		}
	}
	return nil, errs.New(errs.NotFound, "site %s is not registered", id)
}

// MailpitHost is the hostname that serves the Mailpit UI through the router.
func MailpitHost(cfg config.Config) string { return "mailpit." + cfg.TLD }

func (d *Daemon) ensureMailpit(ctx context.Context) error {
	bin, err := d.rt.Mailpit(ctx)
	if err != nil {
		return err
	}
	return d.sup.Start(ctx, services.MailpitSpec(d.paths, bin, d.cfg.MailSMTPPort, d.cfg.MailHTTPPort))
}

func (d *Daemon) startSite(ctx context.Context, id string) (SiteStatus, error) {
	unlock := d.lockSite(id)
	defer unlock()
	s, err := d.loadSite(id)
	if err != nil {
		return SiteStatus{}, err
	}
	err = d.startSiteLocked(ctx, s)
	if err != nil {
		d.sup.StopPrefix(context.Background(), id+"/")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.errors[id] = errs.As(err).Message
	} else {
		delete(d.errors, id)
		d.desired[id] = true
		d.saveState()
	}
	d.refreshRoutes()
	return d.siteStatus(s.ID, s.Name), err
}

func (d *Daemon) startSiteLocked(ctx context.Context, s *site.Site) error {
	php, err := d.rt.PHP(ctx, s.Manifest.PHP)
	if err != nil {
		return err
	}
	dbrt, err := d.rt.Database(ctx, s.Manifest.Database)
	if err != nil {
		return err
	}
	mailpitBin, err := d.rt.Mailpit(ctx)
	if err != nil {
		return err
	}
	l := services.NewLayout(d.paths, s)
	urls := site.NewURLs(d.cfg.HTTPPort, d.cfg.HTTPSPort)
	phpOpts := services.PHPOptions{
		PHP:        php,
		CABundle:   d.paths.CABundle(),
		MailpitBin: mailpitBin,
		SMTPPort:   d.cfg.MailSMTPPort,
		Env:        services.SiteEnv(l, urls.Home(s)),
	}
	dbOpts := services.DBOptions{DB: dbrt, Port: s.DBPort}
	if err := services.WritePHPConfig(l, phpOpts); err != nil {
		return err
	}
	if err := services.WriteMySQLConfig(l, dbOpts); err != nil {
		return err
	}
	if err := services.EnsureDataDir(ctx, d.paths, l, dbOpts, d.logger.Printf); err != nil {
		return err
	}
	if err := wp.InstallMUPlugin(s.WebRoot()); err != nil {
		d.logger.Printf("install mu-plugin for %s: %v", s.Name, err)
	}
	if err := d.ensureMailpit(ctx); err != nil {
		d.logger.Printf("mailpit: %v", err) // mail capture is not fatal for the site
	}

	var wg sync.WaitGroup
	var dbErr, phpErr error
	wg.Add(2)
	go func() { defer wg.Done(); dbErr = d.sup.Start(ctx, services.MySQLSpec(l, dbOpts)) }()
	go func() { defer wg.Done(); phpErr = d.sup.Start(ctx, services.FPMSpec(l, phpOpts)) }()
	wg.Wait()
	return errors.Join(dbErr, phpErr)
}

func (d *Daemon) stopSite(ctx context.Context, id string) (SiteStatus, error) {
	unlock := d.lockSite(id)
	defer unlock()
	name := id
	if s, err := d.loadSite(id); err == nil {
		name = s.Name
	}
	d.sup.StopPrefix(ctx, id+"/")
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.desired, id)
	delete(d.errors, id)
	d.saveState()
	d.refreshRoutes()
	d.logs.close(id)
	if !d.anyDesired() {
		_ = d.sup.Stop(ctx, services.MailpitName)
	}
	return d.siteStatus(id, name), nil
}

func (d *Daemon) anyDesired() bool { return len(d.desired) > 0 }

// siteStatus reports a site's state. Callers must hold d.mu.
func (d *Daemon) siteStatus(id, name string) SiteStatus {
	phpState, _ := d.sup.Status(id + "/php")
	dbState, _ := d.sup.Status(id + "/db")
	st := SiteStatus{ID: id, Name: name, PHP: string(phpState), DB: string(dbState), Error: d.errors[id]}
	switch {
	case phpState == supervisor.StateRunning && dbState == supervisor.StateRunning:
		st.State = SiteRunning
	case phpState == supervisor.StateFailed || dbState == supervisor.StateFailed || st.Error != "":
		st.State = SiteFailed
	case phpState == supervisor.StateStarting || dbState == supervisor.StateStarting:
		st.State = SiteStarting
	default:
		st.State = SiteStopped
	}
	return st
}

// refreshRoutes rebuilds the router table from the registry. Must hold d.mu (or be in startup).
func (d *Daemon) refreshRoutes() {
	entries, err := d.reg.List()
	if err != nil {
		d.logger.Printf("read registry: %v", err)
		return
	}
	routes := make([]router.Route, 0, len(entries))
	for _, e := range entries {
		s, err := site.Load(e)
		if err != nil {
			continue
		}
		l := services.NewLayout(d.paths, s)
		phpState, _ := d.sup.Status(s.ID + "/php")
		r := router.Route{
			SiteID:    s.ID,
			Name:      s.Name,
			Hosts:     s.Hostnames(),
			DocRoot:   s.WebRoot(),
			FPMSocket: l.FPMSocket(),
			HTTPS:     s.Manifest.HTTPS,
			Multisite: s.Manifest.Multisite,
			Running:   phpState == supervisor.StateRunning || phpState == supervisor.StateStarting,
			Params:    map[string]string{"WPF_SITE": s.Name},
		}
		if r.Running {
			r.AccessLog, r.ErrorLog = d.logs.open(s.ID, l.AccessLog(), l.WebErrorLog())
		}
		routes = append(routes, r)
	}
	proxies := []router.Proxy{{Hosts: []string{MailpitHost(d.cfg)}, Target: fmt.Sprintf("http://127.0.0.1:%d", d.cfg.MailHTTPPort), HTTPS: true}}
	d.router.SetRoutes(routes, proxies)
}

func (d *Daemon) status() Status {
	st := Status{
		Version:   buildinfo.String(),
		PID:       os.Getpid(),
		StartedAt: d.started,
		HTTPPort:  d.cfg.HTTPPort,
		HTTPSPort: d.cfg.HTTPSPort,
		Sites:     []SiteStatus{},
	}
	st.Exe, st.ExeModTime = d.exe, d.exeMod
	mp, _ := d.sup.Status(services.MailpitName)
	st.Mailpit = string(mp)
	entries, _ := d.reg.List()
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range entries {
		st.Sites = append(st.Sites, d.siteStatus(e.ID, e.Name))
	}
	return st
}

func startupErrorPath(p paths.Paths) string { return filepath.Join(p.Run(), "wpfd.error") }

func writeStartupError(p paths.Paths, err error) {
	b, _ := json.Marshal(errs.As(err))
	_ = os.WriteFile(startupErrorPath(p), b, 0o644)
}

func exeIdentity() (string, int64) {
	exe, err := os.Executable()
	if err != nil {
		return "", 0
	}
	return identity(exe)
}

// identity resolves symlinks and returns the path and modification time of a binary, used to
// detect when the daemon is running an outdated build.
func identity(exe string) (string, int64) {
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	fi, err := os.Stat(exe)
	if err != nil {
		return exe, 0
	}
	return exe, fi.ModTime().UnixNano()
}
