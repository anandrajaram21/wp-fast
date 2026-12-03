package router

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// kind is what the router should do with a request path.
type kind int

const (
	kindNotFound kind = iota
	kindForbidden
	kindRedirectSlash
	kindStatic
	kindPHP
)

// resolution is the outcome of mapping a URL path onto the document root.
type resolution struct {
	Kind       kind
	File       string // absolute filesystem path (static file or PHP script)
	ScriptName string // URL path of the PHP script, e.g. /wp-admin/index.php
	PathInfo   string // trailing path after the script, e.g. /bar for /foo.php/bar
}

var (
	msContentRe = regexp.MustCompile(`^/[_0-9a-zA-Z-]+/(wp-(content|admin|includes).*)`)
	msPHPRe     = regexp.MustCompile(`(?i)^/[_0-9a-zA-Z-]+/(.*\.php(?:/.*)?)$`)
)

// resolve decides how to serve urlPath (already percent-decoded) from docRoot. It mirrors
// the usual nginx WordPress config: try the file, then the directory, then /index.php.
func resolve(docRoot, urlPath, multisite string) resolution {
	if urlPath == "" || urlPath[0] != '/' {
		urlPath = "/" + urlPath
	}
	if strings.ContainsRune(urlPath, 0) || hasDotDot(urlPath) {
		return resolution{Kind: kindForbidden}
	}
	trailingSlash := strings.HasSuffix(urlPath, "/")
	p := path.Clean(urlPath)
	if forbidden(p) {
		return resolution{Kind: kindForbidden}
	}

	exists := func(p string) bool {
		_, err := os.Stat(filepath.Join(docRoot, filepath.FromSlash(p))) //nolint:gosec // G703: p is path.Clean'd and dot-dot/NUL checked above
		return err == nil
	}
	if multisite == "subdirectory" {
		for _, re := range []*regexp.Regexp{msContentRe, msPHPRe} {
			if m := re.FindStringSubmatch(p); m != nil && exists("/"+m[1]) {
				p = "/" + m[1]
				break
			}
		}
	}

	// PATH_INFO form: /foo.php/bar. Compare case-insensitively: on case-insensitive
	// filesystems /FOO.PHP/bar still names a PHP script and must never be served raw.
	// asciiLower keeps byte offsets identical to p (strings.ToLower may not).
	if i := strings.Index(asciiLower(p), ".php/"); i >= 0 {
		script := p[:i+4]
		if file, ok := regularFile(docRoot, script); ok && isPHP(script) {
			return resolution{Kind: kindPHP, File: file, ScriptName: script, PathInfo: p[i+4:]}
		}
	}

	full := filepath.Join(docRoot, filepath.FromSlash(p))
	info, err := os.Stat(full) //nolint:gosec // G703: p is path.Clean'd and dot-dot/NUL checked above
	switch {
	case err == nil && info.IsDir():
		if !trailingSlash && p != "/" {
			return resolution{Kind: kindRedirectSlash}
		}
		dir := strings.TrimSuffix(p, "/") + "/"
		if file, ok := regularFile(docRoot, dir+"index.php"); ok {
			return resolution{Kind: kindPHP, File: file, ScriptName: dir + "index.php"}
		}
		if file, ok := regularFile(docRoot, dir+"index.html"); ok {
			return resolution{Kind: kindStatic, File: file}
		}
	case err == nil && info.Mode().IsRegular() && !trailingSlash:
		if real, rerr := filepath.EvalSymlinks(full); rerr == nil && forbidden("/"+filepath.Base(real)) {
			return resolution{Kind: kindForbidden}
		}
		if isPHP(p) {
			return resolution{Kind: kindPHP, File: full, ScriptName: p}
		}
		return resolution{Kind: kindStatic, File: full}
	}

	// Front controller: WordPress handles pretty permalinks and 404s itself.
	if file, ok := regularFile(docRoot, "/index.php"); ok {
		return resolution{Kind: kindPHP, File: file, ScriptName: "/index.php"}
	}
	return resolution{Kind: kindNotFound}
}

func regularFile(docRoot, urlPath string) (string, bool) {
	full := filepath.Join(docRoot, filepath.FromSlash(urlPath))
	info, err := os.Stat(full) //nolint:gosec // G703: urlPath cleaned and dot-dot checked in resolve()
	return full, err == nil && info.Mode().IsRegular()
}

func isPHP(p string) bool { return strings.EqualFold(path.Ext(p), ".php") }

func hasDotDot(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// forbidden blocks hidden files (.git, .env, .htaccess, .user.ini, ...) except
// /.well-known/, and wp-config.php plus its backups (wp-config.php.bak, wp-config.old, ...)
// anywhere in the path, including the PATH_INFO form /wp-config.php/x.
func forbidden(cleanPath string) bool {
	segs := strings.Split(strings.TrimPrefix(cleanPath, "/"), "/")
	for i, seg := range segs {
		if strings.HasPrefix(seg, ".") && (i != 0 || seg != ".well-known") {
			return true
		}
		if strings.HasPrefix(asciiLower(seg), "wp-config.") {
			return true
		}
	}
	return false
}

// asciiLower lowercases ASCII letters only, preserving byte length and offsets.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
