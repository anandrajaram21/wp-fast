package router

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/fcgi"
)

// maxSpoolBytes caps chunked upload spooling (matches php.ini post_max_size).
const maxSpoolBytes = 512 << 20

var errBodyTooLarge = errors.New("request body exceeds maximum size")

// servePHP runs a PHP script through the site's php-fpm and streams the response.
func (s *Server) servePHP(w http.ResponseWriter, r *http.Request, e *entry, res resolution, host string) {
	body, length, cleanup, err := requestBody(r)
	if err != nil {
		if errors.Is(err, errBodyTooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "could not read request body", http.StatusBadRequest)
		return
	}
	defer cleanup()

	var abortBody func()
	if body == r.Body {
		rc := http.NewResponseController(w)
		abortBody = func() { _ = rc.SetReadDeadline(time.Now()) }
	}
	params := s.phpParams(r, e.route, res, host, length)
	resp, err := e.client.Do(r.Context(), &fcgi.Request{Params: params, Body: body, AbortBody: abortBody, Stderr: e.errlog})
	if err != nil {
		if r.Context().Err() == nil {
			s.cfg.Logf("router: %s: php request %s failed: %v", e.route.Name, requestURI(r), err)
			pagePHPDown(w, e.route.Name)
		}
		return
	}
	defer func() { _ = resp.Body.Close() }()

	// Strip hop-by-hop headers (RFC 7230 §6.1), including any named by Connection.
	skip := map[string]bool{
		"Connection":          true,
		"Keep-Alive":          true,
		"Proxy-Authenticate":  true,
		"Proxy-Authorization": true,
		"Proxy-Connection":    true,
		"Te":                  true,
		"Trailer":             true,
		"Transfer-Encoding":   true,
		"Upgrade":             true,
	}
	for _, connVal := range resp.Header["Connection"] {
		for _, field := range strings.Split(connVal, ",") {
			if f := textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(field)); f != "" {
				skip[f] = true
			}
		}
	}
	h := w.Header()
	for k, vs := range resp.Header {
		if skip[k] {
			continue
		}
		h[k] = vs
	}
	w.WriteHeader(resp.Status)
	s.stream(w, r, e, resp.Body)
}

// stream copies the body, flushing whenever the upstream has no more data immediately
// available. That keeps streamed output (SSE, progressive rendering) live without paying
// for a flush on every write of a large response.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, e *entry, body io.Reader) {
	rc := http.NewResponseController(w)
	buf := make([]byte, 32*1024)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if n < len(buf) {
				_ = rc.Flush()
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				if r.Context().Err() == nil {
					s.cfg.Logf("router: %s: php stream %s aborted: %v", e.route.Name, requestURI(r), err)
				}
				// Abort the HTTP response so net/http does not emit a clean chunked EOF on truncated output.
				panic(http.ErrAbortHandler)
			}
			_ = rc.Flush()
			return
		}
	}
}

// requestBody returns the body and its length. PHP needs CONTENT_LENGTH to parse POST data,
// so bodies of unknown length (chunked uploads) are spooled to a temp file first.
func requestBody(r *http.Request) (io.Reader, int64, func(), error) {
	noop := func() {}
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return nil, 0, noop, nil
	}
	if r.ContentLength > 0 {
		return r.Body, r.ContentLength, noop, nil
	}
	f, err := os.CreateTemp("", "wpf-body-*")
	if err != nil {
		return nil, 0, noop, err
	}
	cleanup := func() { _ = f.Close(); _ = os.Remove(f.Name()) }
	n, err := io.Copy(f, io.LimitReader(r.Body, maxSpoolBytes+1))
	if err == nil && n > maxSpoolBytes {
		err = errBodyTooLarge
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		cleanup()
		return nil, 0, noop, err
	}
	return f, n, cleanup, nil
}

// phpParams builds the CGI environment, matching nginx's fastcgi_params for WordPress.
func (s *Server) phpParams(r *http.Request, rt *Route, res resolution, host string, length int64) map[string]string {
	p := make(map[string]string, 32+len(r.Header)+len(rt.Params))
	for k, v := range rt.Params {
		p[k] = v
	}
	for k, vs := range r.Header {
		switch k {
		case "Proxy", "Content-Type", "Content-Length": // Proxy: httpoxy mitigation
			continue
		}
		sep := ", "
		if k == "Cookie" {
			sep = "; "
		}
		p["HTTP_"+strings.ToUpper(strings.ReplaceAll(k, "-", "_"))] = strings.Join(vs, sep)
	}
	p["HTTP_HOST"] = r.Host

	scheme, port := "http", s.cfg.HTTPPort
	if r.TLS != nil {
		scheme, port = "https", s.cfg.HTTPSPort
		p["HTTPS"] = "on"
	}
	remoteIP, remotePort, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remoteIP = r.RemoteAddr
	}
	serverIP := "127.0.0.1"
	if la, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		if ip, _, err := net.SplitHostPort(la.String()); err == nil {
			serverIP = ip
		}
	}

	p["GATEWAY_INTERFACE"] = "CGI/1.1"
	p["SERVER_SOFTWARE"] = "wpf"
	p["SERVER_PROTOCOL"] = r.Proto
	p["SERVER_NAME"] = host
	p["SERVER_ADDR"] = serverIP
	p["SERVER_PORT"] = strconv.Itoa(port)
	p["REQUEST_SCHEME"] = scheme
	p["REQUEST_METHOD"] = r.Method
	p["REQUEST_URI"] = requestURI(r)
	p["QUERY_STRING"] = r.URL.RawQuery
	p["DOCUMENT_ROOT"] = rt.DocRoot
	p["DOCUMENT_URI"] = res.ScriptName + res.PathInfo
	p["SCRIPT_FILENAME"] = res.File
	p["SCRIPT_NAME"] = res.ScriptName
	p["PATH_INFO"] = res.PathInfo
	if res.PathInfo != "" {
		p["PATH_TRANSLATED"] = filepath.Join(rt.DocRoot, filepath.FromSlash(res.PathInfo))
	}
	p["CONTENT_TYPE"] = r.Header.Get("Content-Type")
	p["CONTENT_LENGTH"] = ""
	if length > 0 {
		p["CONTENT_LENGTH"] = strconv.FormatInt(length, 10)
	}
	p["REMOTE_ADDR"] = remoteIP
	p["REMOTE_PORT"] = remotePort
	p["REDIRECT_STATUS"] = "200"
	return p
}
