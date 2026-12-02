package router

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFiles(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResolve(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root,
		"index.php", "wp-config.php", "foo.php", "Upper.PHP", "style.css",
		"wp-admin/index.php", "wp-content/x.css", "sub/index.html", "empty/.keep",
		".env", ".git/config", ".well-known/acme.txt",
	)
	type want struct {
		kind     kind
		script   string
		pathInfo string
		file     string
	}
	tests := []struct {
		name, path, multisite string
		want                  want
	}{
		{"root", "/", "", want{kind: kindPHP, script: "/index.php"}},
		{"static", "/style.css", "", want{kind: kindStatic, file: "style.css"}},
		{"dir needs slash", "/wp-admin", "", want{kind: kindRedirectSlash}},
		{"dir index.php", "/wp-admin/", "", want{kind: kindPHP, script: "/wp-admin/index.php"}},
		{"dir index.html", "/sub/", "", want{kind: kindStatic, file: "sub/index.html"}},
		{"dir without index", "/empty/", "", want{kind: kindPHP, script: "/index.php"}},
		{"permalink", "/hello-world/", "", want{kind: kindPHP, script: "/index.php"}},
		{"php file", "/foo.php", "", want{kind: kindPHP, script: "/foo.php"}},
		{"path info", "/foo.php/bar/baz", "", want{kind: kindPHP, script: "/foo.php", pathInfo: "/bar/baz"}},
		{"uppercase php ext never served raw", "/Upper.PHP", "", want{kind: kindPHP, script: "/Upper.PHP"}},
		{"missing php goes to front controller", "/missing.php", "", want{kind: kindPHP, script: "/index.php"}},
		{"file with trailing slash", "/style.css/", "", want{kind: kindPHP, script: "/index.php"}},
		{"dotenv", "/.env", "", want{kind: kindForbidden}},
		{"git", "/.git/config", "", want{kind: kindForbidden}},
		{"nested dotfile", "/wp-content/.htaccess", "", want{kind: kindForbidden}},
		{"well-known allowed", "/.well-known/acme.txt", "", want{kind: kindStatic, file: ".well-known/acme.txt"}},
		{"wp-config", "/wp-config.php", "", want{kind: kindForbidden}},
		{"wp-config any case", "/WP-CONFIG.PHP", "", want{kind: kindForbidden}},
		{"traversal", "/../etc/passwd", "", want{kind: kindForbidden}},
		{"nul byte", "/a\x00b", "", want{kind: kindForbidden}},
		{"ms admin", "/blog1/wp-admin/", "subdirectory", want{kind: kindPHP, script: "/wp-admin/index.php"}},
		{"ms content", "/blog1/wp-content/x.css", "subdirectory", want{kind: kindStatic, file: "wp-content/x.css"}},
		{"ms php", "/blog1/foo.php", "subdirectory", want{kind: kindPHP, script: "/foo.php"}},
		{"ms permalink", "/blog1/hello/", "subdirectory", want{kind: kindPHP, script: "/index.php"}},
		{"no ms rewrite without multisite", "/blog1/wp-content/x.css", "", want{kind: kindPHP, script: "/index.php"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolve(root, tt.path, tt.multisite)
			if got.Kind != tt.want.kind {
				t.Fatalf("kind = %d, want %d (%+v)", got.Kind, tt.want.kind, got)
			}
			if got.ScriptName != tt.want.script || got.PathInfo != tt.want.pathInfo {
				t.Errorf("script=%q pathInfo=%q, want %q %q", got.ScriptName, got.PathInfo, tt.want.script, tt.want.pathInfo)
			}
			if tt.want.kind == kindPHP && got.File != filepath.Join(root, filepath.FromSlash(tt.want.script)) {
				t.Errorf("file = %q", got.File)
			}
			if tt.want.file != "" && got.File != filepath.Join(root, filepath.FromSlash(tt.want.file)) {
				t.Errorf("file = %q, want %q", got.File, tt.want.file)
			}
		})
	}
}

func TestResolveNoFrontController(t *testing.T) {
	root := t.TempDir()
	if got := resolve(root, "/nothing", ""); got.Kind != kindNotFound {
		t.Fatalf("kind = %d, want not found", got.Kind)
	}
}

func TestForbiddenPaths(t *testing.T) {
	for p, want := range map[string]bool{
		"/wp-config.php":            true,
		"/wp-config.php/x":          true,
		"/WP-CONFIG.PHP":            true,
		"/wp-config.php.bak":        true,
		"/wp-config.old":            true,
		"/sub/wp-config.php~":       true,
		"/.env":                     true,
		"/.well-known/acme":         false,
		"/wp-config-sample.php":     false,
		"/wp-content/uploads/a.jpg": false,
	} {
		if got := forbidden(p); got != want {
			t.Errorf("forbidden(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestResolveUnicodePathDoesNotPanic(t *testing.T) {
	root := t.TempDir()
	// Characters whose lowercase form has a different byte length used to cause a slice panic.
	_ = resolve(root, "/ȺȺȺȺ.php/x", "")
}
