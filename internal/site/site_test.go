package site

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"My Site":        "my-site",
		"Client_Site.v2": "client-site-v2",
		"---":            "site",
		"ÜBER cool!!":    "ber-cool",
	} {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseDatabaseSpec(t *testing.T) {
	cases := map[string]DatabaseSpec{
		"mysql":        {EngineMySQL, "8.4"},
		"MariaDB:11.8": {EngineMariaDB, "11.8"},
		"mysql:system": {EngineMySQL, SystemVersion},
	}
	for in, want := range cases {
		got, err := ParseDatabaseSpec(in)
		if err != nil || got != want {
			t.Errorf("ParseDatabaseSpec(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseDatabaseSpec("postgres"); !errs.Is(err, errs.InvalidInput) {
		t.Errorf("postgres should be invalid, got %v", err)
	}
}

func validManifest() *Manifest {
	return &Manifest{Name: "shop", Domain: "shop.local", HTTPS: true, PHP: "8.4", Database: DatabaseSpec{EngineMySQL, "8.4"}, WebRoot: DefaultWebRoot}
}

func TestManifestValidate(t *testing.T) {
	if err := validManifest().Validate(); err != nil {
		t.Fatal(err)
	}
	mutations := map[string]func(m *Manifest){
		"bad name":      func(m *Manifest) { m.Name = "Bad Name" },
		"bad domain":    func(m *Manifest) { m.Domain = "nodot" },
		"bad php":       func(m *Manifest) { m.PHP = "eight" },
		"escaping root": func(m *Manifest) { m.WebRoot = "../outside" },
		"abs root":      func(m *Manifest) { m.WebRoot = "/etc" },
		"multisite":     func(m *Manifest) { m.Multisite = "maybe" },
		"platform":      func(m *Manifest) { m.Platform = "pantheon" },
		"vip commit":    func(m *Manifest) { m.Platform, m.VIP = PlatformVIP, &VIPSpec{MUPlugins: "master"} },
	}
	for name, mutate := range mutations {
		m := validManifest()
		mutate(m)
		if err := m.Validate(); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}

func TestManifestVIP(t *testing.T) {
	m := validManifest()
	if m.IsVIP() {
		t.Fatal("regular site reported as VIP")
	}
	m.Platform = PlatformVIP
	m.VIP = &VIPSpec{MUPlugins: strings.Repeat("0a", 20), Repo: "../client-repo"}
	dir := t.TempDir()
	if err := WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	got, err := ReadManifest(dir)
	if err != nil || !got.IsVIP() || got.VIP.MUPlugins != m.VIP.MUPlugins || got.VIP.Repo != "../client-repo" {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	// Regular sites keep an unchanged wpf.json (no platform keys).
	if err := WriteManifest(dir, validManifest()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ManifestFile)); strings.Contains(string(b), "platform") || strings.Contains(string(b), "vip") {
		t.Fatalf("regular manifest mentions VIP: %s", b)
	}
}

func TestManifestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if err := WriteManifest(dir, validManifest()); err != nil {
		t.Fatal(err)
	}
	m, err := ReadManifest(dir)
	if err != nil || m.Domain != "shop.local" || !m.HTTPS {
		t.Fatalf("round trip: %+v %v", m, err)
	}
	if _, err := ReadManifest(t.TempDir()); !errs.Is(err, errs.NotFound) {
		t.Fatalf("missing manifest should be not_found, got %v", err)
	}
}

func TestRegistryAddFind(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	r := NewRegistry(filepath.Join(root, "sites.json"))
	siteDir := filepath.Join(root, "shop")
	_ = os.MkdirAll(filepath.Join(siteDir, "app", "public"), 0o755)

	a, err := r.Add(ctx, Entry{Name: "shop", Domain: "shop.local", Path: siteDir}, 10000)
	if err != nil || a.ID == "" || a.DBPort != 10000 {
		t.Fatalf("add: %+v %v", a, err)
	}
	b, err := r.Add(ctx, Entry{Name: "blog", Domain: "blog.local", Path: filepath.Join(root, "blog")}, 10000)
	if err != nil || b.DBPort != 10001 {
		t.Fatalf("second add should get next port: %+v %v", b, err)
	}
	if _, err := r.Add(ctx, Entry{Name: "shop", Domain: "x.local", Path: "/x"}, 10000); !errs.Is(err, errs.Conflict) {
		t.Fatalf("duplicate name should conflict, got %v", err)
	}

	for _, q := range []string{"shop", "shop.local", "www.shop.local", a.ID} {
		if e, err := r.Find(q, "/"); err != nil || e.ID != a.ID {
			t.Errorf("Find(%q) = %v, %v", q, e.ID, err)
		}
	}
	if e, err := r.Find("", filepath.Join(siteDir, "app", "public")); err != nil || e.ID != a.ID {
		t.Errorf("cwd lookup failed: %v %v", e, err)
	}
	if _, err := r.Find("", root); !errs.Is(err, errs.Usage) {
		t.Errorf("cwd outside sites should be a usage error, got %v", err)
	}
	// A domain-like query that matches nothing must not resolve to the site containing cwd.
	if _, err := r.Find("old.local", siteDir); !errs.Is(err, errs.NotFound) {
		t.Errorf("unknown domain inside a site dir should be not_found, got %v", err)
	}
	if e, err := r.Find(".", siteDir); err != nil || e.ID != a.ID {
		t.Errorf("Find(\".\") inside site = %v, %v", e.ID, err)
	}
	if _, err := r.Find("nope", "/"); !errs.Is(err, errs.NotFound) {
		t.Errorf("unknown site should be not_found, got %v", err)
	}
	if err := r.Remove(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := r.List(); len(list) != 1 || list[0].Name != "blog" {
		t.Fatalf("after remove: %+v", list)
	}
}

func TestURLs(t *testing.T) {
	s := &Site{Manifest: validManifest()}
	if got := NewURLs(80, 443).Home(s); got != "https://shop.local" {
		t.Errorf("default ports: %s", got)
	}
	if got := NewURLs(8080, 8443).Home(s); got != "https://shop.local:8443" {
		t.Errorf("custom ports: %s", got)
	}
	s.Manifest.HTTPS = false
	if got := NewURLs(8080, 8443).Home(s); got != "http://shop.local:8080" {
		t.Errorf("http custom port: %s", got)
	}
}

func TestReadManifestRejectsEscapingWebroot(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, ManifestFile), []byte(`{"name":"x","domain":"x.local","php":"8.4","database":{"engine":"mysql","version":"8.4"},"webroot":"../.."}`), 0o644)
	if _, err := ReadManifest(dir); err == nil {
		t.Fatal("a manifest pointing the webroot outside the site must be rejected")
	}
}
