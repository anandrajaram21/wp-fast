// Package router is wpf's front door: one HTTP and one HTTPS listener that route requests by
// Host to the right site, serve static files directly, hand PHP to the site's php-fpm over
// FastCGI, and reverse-proxy auxiliary tools such as the Mailpit UI.
package router

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fcgi"
	"github.com/anandrajaram21/wp-fast/internal/hosts"
)

// Route maps hostnames to a WordPress site.
type Route struct {
	SiteID, Name string
	Hosts        []string          // lowercase hostnames, e.g. "mysite.local", "www.mysite.local"
	DocRoot      string            // absolute document root
	FPMSocket    string            // unix socket of the site's php-fpm
	HTTPS        bool              // plain-HTTP requests are redirected to HTTPS
	Multisite    string            // "", "subdirectory" or "subdomain"
	Running      bool              // false serves a "site is stopped" page
	Params       map[string]string // extra FastCGI params for every PHP request
	AccessLog    io.Writer         // optional, combined log format
	ErrorLog     io.Writer         // optional, receives PHP's FastCGI stderr
}

// Proxy maps hostnames to an HTTP backend (e.g. the Mailpit web UI).
type Proxy struct {
	Hosts  []string
	Target string // e.g. "http://127.0.0.1:8025"
	HTTPS  bool
}

// Config configures the router.
type Config struct {
	HTTPAddr, HTTPSAddr string // listen addresses, e.g. ":80", ":443"; empty disables a listener
	HTTPPort, HTTPSPort int    // public ports for building URLs (default 80/443)
	AllowLAN            bool   // serve non-loopback clients
	// Issue returns a certificate for host. It is only called for hosts the router knows.
	Issue func(host string) (*tls.Certificate, error)
	Logf  func(format string, args ...any)
}

// Server is the router. Routes can be swapped at any time without locking.
type Server struct {
	cfg   Config
	table atomic.Pointer[table]

	mu        sync.Mutex
	httpSrv   *http.Server
	httpsSrv  *http.Server
	listeners []net.Listener
}

// New creates a router. Call SetRoutes and Start to begin serving.
func New(cfg Config) *Server {
	if cfg.HTTPPort == 0 {
		cfg.HTTPPort = 80
	}
	if cfg.HTTPSPort == 0 {
		cfg.HTTPSPort = 443
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	s := &Server{cfg: cfg}
	s.table.Store(&table{exact: map[string]*entry{}})
	return s
}

// table is an immutable host lookup structure.
type table struct {
	exact  map[string]*entry
	suffix []suffixEntry // subdomain multisite: any host ending in "."+domain
}

type suffixEntry struct {
	suffix string
	e      *entry
}

// entry is a route or proxy prepared for serving.
type entry struct {
	route  *Route
	proxy  *httputil.ReverseProxy
	https  bool
	client *fcgi.Client
	access io.Writer
	errlog io.Writer
}

func (t *table) lookup(host string) *entry {
	if e, ok := t.exact[host]; ok {
		return e
	}
	for _, s := range t.suffix {
		if len(host) > len(s.suffix) && strings.HasSuffix(host, s.suffix) {
			return s.e
		}
	}
	return nil
}

// SetRoutes atomically replaces the routing table.
func (s *Server) SetRoutes(routes []Route, proxies []Proxy) {
	t := &table{exact: map[string]*entry{}}
	// Deduplicate lockedWriters only within the active routing table so closed log files
	// are garbage-collected instead of accumulating across site restarts.
	locked := map[io.Writer]*lockedWriter{}
	wrap := func(w io.Writer) io.Writer {
		if w == nil {
			return nil
		}
		if lw, ok := w.(*lockedWriter); ok {
			return lw
		}
		if !isComparable(w) {
			return &lockedWriter{w: w}
		}
		if lw, ok := locked[w]; ok {
			return lw
		}
		lw := &lockedWriter{w: w}
		locked[w] = lw
		return lw
	}
	for i := range routes {
		r := routes[i]
		r.Hosts = append([]string(nil), r.Hosts...)
		e := &entry{
			route:  &r,
			https:  r.HTTPS,
			client: &fcgi.Client{Network: "unix", Address: r.FPMSocket, DialTimeout: 3 * time.Second},
			access: wrap(r.AccessLog),
			errlog: wrap(r.ErrorLog),
		}
		for _, h := range r.Hosts {
			h = normalizeHost(h)
			t.exact[h] = e
			if r.Multisite == "subdomain" && !strings.HasPrefix(h, "www.") {
				t.suffix = append(t.suffix, suffixEntry{suffix: "." + h, e: e})
			}
		}
	}
	proxyTransport := http.DefaultTransport.(*http.Transport).Clone()
	proxyTransport.ResponseHeaderTimeout = 30 * time.Second
	for _, p := range proxies {
		target, err := url.Parse(p.Target)
		if err != nil {
			s.cfg.Logf("router: invalid proxy target %q: %v", p.Target, err)
			continue
		}
		rp := &httputil.ReverseProxy{
			Transport: proxyTransport,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				pr.SetXForwarded()
			},
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				s.cfg.Logf("router: proxy %s failed: %v", p.Target, err)
				http.Error(w, "upstream service unavailable", http.StatusBadGateway)
			},
			ErrorLog: log.New(logWriter(s.cfg.Logf), "proxy: ", 0),
		}
		e := &entry{proxy: rp, https: p.HTTPS}
		for _, h := range p.Hosts {
			t.exact[normalizeHost(h)] = e
		}
	}
	s.table.Store(t)
}

// Handler returns the request handler shared by both listeners.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serveHTTP) }

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	host := normalizeHost(r.Host)
	e := s.table.Load().lookup(host)
	if e == nil {
		pageUnknownHost(w)
		return
	}
	if e.https && r.TLS == nil {
		http.Redirect(w, r, s.httpsURL(host, r), http.StatusMovedPermanently) //nolint:gosec // G710: host matched registered site in route table
		return
	}
	if e.proxy != nil {
		e.proxy.ServeHTTP(w, r)
		return
	}
	if e.access != nil {
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		defer func() { writeAccessLog(e.access, r, rec, start) }()
		w = rec
	}
	s.serveSite(w, r, e, host)
}

func (s *Server) serveSite(w http.ResponseWriter, r *http.Request, e *entry, host string) {
	rt := e.route
	if !rt.Running {
		pageStopped(w, rt.Name)
		return
	}
	res := resolve(rt.DocRoot, r.URL.Path, rt.Multisite)
	switch res.Kind {
	case kindForbidden:
		pageForbidden(w)
	case kindNotFound:
		pageNotFound(w)
	case kindRedirectSlash:
		// Normalize leading slashes so "//wp-admin" never becomes a protocol-relative open redirect.
		clean := "/" + strings.TrimLeft(path.Clean(r.URL.EscapedPath()), "/")
		loc := strings.TrimSuffix(clean, "/") + "/"
		if r.URL.RawQuery != "" {
			loc += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, loc, http.StatusMovedPermanently) //nolint:gosec // G710: normalized single-leading-slash relative path
	case kindStatic:
		serveStatic(w, r, res.File)
	case kindPHP:
		s.servePHP(w, r, e, res, host)
	}
}

func (s *Server) httpsURL(host string, r *http.Request) string {
	if s.cfg.HTTPSPort != 443 {
		host = fmt.Sprintf("%s:%d", host, s.cfg.HTTPSPort)
	}
	return "https://" + host + requestURI(r)
}

// Start binds the configured listeners and serves in the background. Bind failures are
// returned synchronously so callers can report them.
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	errLog := log.New(logWriter(s.cfg.Logf), "http: ", 0)
	newSrv := func() *http.Server {
		return &http.Server{
			Handler:           s.Handler(),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
			ErrorLog:          errLog,
		}
	}
	var httpLn, httpsLn net.Listener
	var err error
	if s.cfg.HTTPAddr != "" {
		if httpLn, err = s.listen(s.cfg.HTTPAddr); err != nil {
			return err
		}
	}
	if s.cfg.HTTPSAddr != "" {
		if httpsLn, err = s.listen(s.cfg.HTTPSAddr); err != nil {
			if httpLn != nil {
				_ = httpLn.Close()
			}
			return err
		}
	}
	if httpLn != nil {
		s.httpSrv = newSrv()
		s.listeners = append(s.listeners, httpLn)
		go s.serve(s.httpSrv, httpLn, false)
	}
	if httpsLn != nil {
		s.httpsSrv = newSrv()
		s.httpsSrv.TLSConfig = &tls.Config{
			MinVersion:     tls.VersionTLS12,
			NextProtos:     []string{"h2", "http/1.1"},
			GetCertificate: s.getCertificate,
		}
		s.listeners = append(s.listeners, httpsLn)
		go s.serve(s.httpsSrv, httpsLn, true)
	}
	return nil
}

func (s *Server) serve(srv *http.Server, ln net.Listener, tlsOn bool) {
	var err error
	if tlsOn {
		err = srv.ServeTLS(ln, "", "")
	} else {
		err = srv.Serve(ln)
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.cfg.Logf("router: serve %s: %v", ln.Addr(), err)
	}
}

func (s *Server) listen(addr string) (net.Listener, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", addr)
	if err != nil {
		switch {
		case errors.Is(err, syscall.EADDRINUSE):
			return nil, errs.Wrap(err, errs.PortInUse, "cannot listen on %s: address already in use", addr).
				WithHint("another local web server (or a second wpf daemon) is using the port; stop it, or change http_port/https_port in ~/.wpf/config.json")
		case errors.Is(err, syscall.EACCES):
			return nil, errs.Wrap(err, errs.SetupRequired, "cannot listen on %s: permission denied", addr).
				WithHint("run `wpf setup`")
		}
		return nil, errs.Wrap(err, errs.Unavailable, "cannot listen on %s", addr)
	}
	if !s.cfg.AllowLAN {
		ln = loopbackListener{Listener: ln}
	}
	return ln, nil
}

// Shutdown gracefully stops both listeners concurrently.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srvs := []*http.Server{s.httpSrv, s.httpsSrv}
	s.httpSrv, s.httpsSrv, s.listeners = nil, nil, nil
	s.mu.Unlock()

	var wg sync.WaitGroup
	errList := make([]error, len(srvs))
	for i, srv := range srvs {
		if srv == nil {
			continue
		}
		wg.Add(1)
		go func(idx int, server *http.Server) {
			defer wg.Done()
			errList[idx] = server.Shutdown(ctx)
		}(i, srv)
	}
	wg.Wait()
	return errors.Join(errList...)
}

func (s *Server) getCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	host := normalizeHost(hello.ServerName)
	if host == "" {
		return nil, errors.New("router: client sent no SNI server name")
	}
	if !hosts.ValidHostname(host) {
		return nil, fmt.Errorf("router: invalid SNI host %q", host)
	}
	if s.table.Load().lookup(host) == nil {
		return nil, fmt.Errorf("router: no site for %q", host)
	}
	if s.cfg.Issue == nil {
		return nil, errors.New("router: TLS is not configured")
	}
	return s.cfg.Issue(host)
}

func normalizeHost(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.TrimSuffix(strings.ToLower(h), ".")
}

func requestURI(r *http.Request) string {
	if r.RequestURI != "" && r.RequestURI[0] == '/' {
		return r.RequestURI
	}
	u := r.URL.RequestURI()
	if u == "" || u[0] != '/' {
		return "/" + u
	}
	return u
}

// logWriter adapts Logf to an io.Writer for log.Logger.
type logWriter func(format string, args ...any)

func (f logWriter) Write(p []byte) (int, error) {
	f("%s", strings.TrimRight(string(p), "\n"))
	return len(p), nil
}
