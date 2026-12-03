package router

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/fcgi"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

func newTestServer(t *testing.T, routes []Route, proxies []Proxy) *Server {
	t.Helper()
	s := New(Config{Logf: t.Logf})
	s.SetRoutes(routes, proxies)
	return s
}

func do(s *Server, req *http.Request) *http.Response {
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec.Result()
}

func tlsRequest(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.TLS = &tls.ConnectionState{}
	return r
}

func TestUnknownHost(t *testing.T) {
	s := newTestServer(t, nil, nil)
	resp := do(s, httptest.NewRequest("GET", "http://nope.local/", nil))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestHTTPSRedirect(t *testing.T) {
	route := Route{Name: "mysite", Hosts: []string{"mysite.local"}, HTTPS: true, Running: true, DocRoot: t.TempDir()}
	for _, tc := range []struct {
		port int
		want string
	}{
		{443, "https://mysite.local/hello/?a=1"},
		{8443, "https://mysite.local:8443/hello/?a=1"},
	} {
		s := New(Config{HTTPSPort: tc.port})
		s.SetRoutes([]Route{route}, nil)
		resp := do(s, httptest.NewRequest("GET", "http://MySite.local:80/hello/?a=1", nil))
		if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != tc.want {
			t.Errorf("port %d: got %d %q, want %q", tc.port, resp.StatusCode, resp.Header.Get("Location"), tc.want)
		}
	}
}

func TestStoppedSite(t *testing.T) {
	s := newTestServer(t, []Route{{Name: "mysite", Hosts: []string{"mysite.local"}, DocRoot: t.TempDir()}}, nil)
	resp := do(s, httptest.NewRequest("GET", "http://mysite.local/", nil))
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "wpf start mysite") {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}
}

func TestStaticAndDeny(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, ".env")
	if err := os.WriteFile(filepath.Join(root, "app.css"), []byte("body{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	var access strings.Builder
	s := newTestServer(t, []Route{{Name: "mysite", Hosts: []string{"mysite.local"}, DocRoot: root, Running: true, AccessLog: &syncBuilder{b: &access}}}, nil)

	resp := do(s, httptest.NewRequest("GET", "http://mysite.local/app.css", nil))
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(body) != "body{}" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/css") {
		t.Fatalf("static: %d %q %q", resp.StatusCode, body, resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(access.String(), `"GET /app.css HTTP/1.1" 200 6`) {
		t.Errorf("access log missing line: %q", access.String())
	}

	resp = do(s, httptest.NewRequest("GET", "http://mysite.local/.env", nil))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("dotfile: %d", resp.StatusCode)
	}
}

type syncBuilder struct {
	mu sync.Mutex
	b  *strings.Builder
}

func (s *syncBuilder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// shortSocketPath returns a unix socket path short enough for macOS's 104-byte limit.
func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "wpfr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "php.sock")
}

type captured struct {
	env     map[string]string
	header  http.Header
	uri     string
	tls     bool
	form    string
	method  string
	remote  string
	hostHdr string
}

func startFakeFPM(t *testing.T, socket string, got chan<- captured) {
	t.Helper()
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		_ = fcgi.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := captured{env: fcgi.ProcessEnv(r), header: r.Header.Clone(), uri: r.URL.RequestURI(), tls: r.TLS != nil, form: r.FormValue("field"), method: r.Method, remote: r.RemoteAddr, hostHdr: r.Host}
			got <- c
			w.Header().Add("Set-Cookie", "a=1")
			w.Header().Add("Set-Cookie", "b=2")
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "hello from php")
		}))
	}()
}

func TestPHPEndToEnd(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, "index.php", "foo.php")
	socket := shortSocketPath(t)
	got := make(chan captured, 1)
	startFakeFPM(t, socket, got)

	var stderr strings.Builder
	s := newTestServer(t, []Route{{
		Name: "mysite", Hosts: []string{"mysite.local", "www.mysite.local"}, DocRoot: root, FPMSocket: socket,
		Running: true, HTTPS: true, Params: map[string]string{"WPF_SITE": "mysite"}, ErrorLog: &syncBuilder{b: &stderr},
	}}, nil)

	req := tlsRequest("POST", "https://www.mysite.local/foo.php/extra?x=1", strings.NewReader("field=value"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Custom", "yes")
	req.Header.Set("Proxy", "http://evil")
	resp := do(s, req)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(body) != "hello from php" {
		t.Fatalf("got %d %q", resp.StatusCode, body)
	}
	if len(resp.Header.Values("Set-Cookie")) != 2 {
		t.Errorf("Set-Cookie %v", resp.Header.Values("Set-Cookie"))
	}

	var c captured
	select {
	case c = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("php never called")
	}
	checks := map[string]string{
		"SCRIPT_FILENAME": filepath.Join(root, "foo.php"),
		"DOCUMENT_ROOT":   root,
		"WPF_SITE":        "mysite",
		"REQUEST_SCHEME":  "https",
		"SERVER_NAME":     "www.mysite.local",
		"SERVER_PORT":     "443",
	}
	for k, want := range checks {
		if c.env[k] != want {
			t.Errorf("%s = %q, want %q", k, c.env[k], want)
		}
	}
	if c.uri != "/foo.php/extra?x=1" {
		t.Errorf("REQUEST_URI = %q", c.uri)
	}
	if !c.tls {
		t.Error("HTTPS=on not delivered")
	}
	if c.header.Get("X-Custom") != "yes" {
		t.Error("HTTP_X_CUSTOM missing")
	}
	if c.header.Get("Proxy") != "" {
		t.Error("Proxy header must be dropped (httpoxy)")
	}
	if c.form != "value" || c.method != "POST" {
		t.Errorf("form=%q method=%q", c.form, c.method)
	}
	if c.hostHdr != "www.mysite.local" {
		t.Errorf("HTTP_HOST = %q", c.hostHdr)
	}
}

func TestPHPDown(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, "index.php")
	s := newTestServer(t, []Route{{Name: "mysite", Hosts: []string{"mysite.local"}, DocRoot: root, FPMSocket: "/tmp/wpf-nonexistent.sock", Running: true}}, nil)
	resp := do(s, httptest.NewRequest("GET", "http://mysite.local/", nil))
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "wpf logs mysite --service php") {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}
}

func TestSubdomainMultisiteAndProxy(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "mailpit")
	}))
	defer backend.Close()
	s := newTestServer(t,
		[]Route{{Name: "net", Hosts: []string{"net.local"}, DocRoot: t.TempDir(), Multisite: "subdomain"}},
		[]Proxy{{Hosts: []string{"mailpit.local"}, Target: backend.URL}},
	)
	if s.table.Load().lookup("blog.net.local") == nil {
		t.Error("subdomain not routed")
	}
	if s.table.Load().lookup("evilnet.local") != nil {
		t.Error("suffix match must respect label boundary")
	}
	resp := do(s, httptest.NewRequest("GET", "http://mailpit.local/", nil))
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "mailpit" {
		t.Fatalf("proxy body %q", body)
	}
}

func TestGetCertificate(t *testing.T) {
	var issued []string
	s := New(Config{Issue: func(host string) (*tls.Certificate, error) {
		issued = append(issued, host)
		return &tls.Certificate{}, nil
	}})
	s.SetRoutes([]Route{{Name: "a", Hosts: []string{"a.local"}}}, []Proxy{{Hosts: []string{"mailpit.local"}, Target: "http://127.0.0.1:1"}})
	if _, err := s.getCertificate(&tls.ClientHelloInfo{ServerName: "unknown.local"}); err == nil {
		t.Error("unknown host must not get a certificate")
	}
	if _, err := s.getCertificate(&tls.ClientHelloInfo{}); err == nil {
		t.Error("empty SNI must fail")
	}
	for _, h := range []string{"A.local", "mailpit.local"} {
		if _, err := s.getCertificate(&tls.ClientHelloInfo{ServerName: h}); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
	if strings.Join(issued, ",") != "a.local,mailpit.local" {
		t.Errorf("issued %v", issued)
	}
}

func TestStartPortInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	s := New(Config{HTTPAddr: ln.Addr().String()})
	if err := s.Start(); !errs.Is(err, errs.PortInUse) {
		t.Fatalf("err = %v, want port_in_use", err)
	}
}

func TestStartServeShutdown(t *testing.T) {
	s := New(Config{HTTPAddr: "127.0.0.1:0"})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	addr := s.listeners[0].Addr().String()
	resp, err := http.Get("http://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status %d", resp.StatusCode)
	}
	if err := s.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestPHPParams(t *testing.T) {
	s := New(Config{HTTPSPort: 8443})
	rt := &Route{DocRoot: "/srv", Params: map[string]string{"WPF_SITE": "x", "SCRIPT_NAME": "overridden"}}
	req := tlsRequest("GET", "https://x.local:8443/foo.php/a/b?q=1", nil)
	req.Header.Add("Cookie", "a=1")
	req.Header.Add("Cookie", "b=2")
	req.RemoteAddr = "127.0.0.1:5555"
	res := resolution{Kind: kindPHP, File: "/srv/foo.php", ScriptName: "/foo.php", PathInfo: "/a/b"}
	p := s.phpParams(req, rt, res, "x.local", 0)
	for k, want := range map[string]string{
		"SCRIPT_NAME":     "/foo.php",
		"PATH_INFO":       "/a/b",
		"PATH_TRANSLATED": "/srv/a/b",
		"DOCUMENT_URI":    "/foo.php/a/b",
		"REQUEST_URI":     "/foo.php/a/b?q=1",
		"QUERY_STRING":    "q=1",
		"HTTPS":           "on",
		"SERVER_PORT":     "8443",
		"HTTP_COOKIE":     "a=1; b=2",
		"REMOTE_ADDR":     "127.0.0.1",
		"REMOTE_PORT":     "5555",
		"REDIRECT_STATUS": "200",
		"WPF_SITE":        "x",
		"CONTENT_LENGTH":  "",
	} {
		if p[k] != want {
			t.Errorf("%s = %q, want %q", k, p[k], want)
		}
	}
}

// A POST must not poison its HTTP/1.1 keep-alive connection: later PHP requests on the same
// connection have to get real responses, not empty 200s from a cancelled connection context.
func TestKeepAliveAfterPOST(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, "index.php", "foo.php")
	socket := shortSocketPath(t)
	got := make(chan captured, 10)
	startFakeFPM(t, socket, got)
	s := newTestServer(t, []Route{{
		Name: "mysite", Hosts: []string{"mysite.local"}, DocRoot: root, FPMSocket: socket, Running: true,
	}}, nil)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	reused := 0
	send := func(method string, body io.Reader) string {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+"/foo.php", body)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "mysite.local"
		if body != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		trace := &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
			if i.Reused {
				reused++
			}
		}}
		resp, err := ts.Client().Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		select {
		case <-got:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s never reached PHP (response %d %q)", method, resp.StatusCode, b)
		}
		return string(b)
	}
	if b := send("POST", strings.NewReader("field=value")); b != "hello from php" {
		t.Fatalf("POST body = %q", b)
	}
	for i := range 3 {
		if b := send("GET", nil); b != "hello from php" {
			t.Fatalf("GET #%d after POST = %q, want the PHP response", i, b)
		}
	}
	if reused == 0 {
		t.Fatal("test did not exercise a reused keep-alive connection")
	}
}
