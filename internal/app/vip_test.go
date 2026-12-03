package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

func mkfiles(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		p := filepath.Join(root, f)
		if strings.HasSuffix(f, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPlanVIP(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	mkfiles(t, repo, "themes/client/style.css", "plugins/p/p.php", "client-mu-plugins/", "vip-config/vip-config.php")
	webroot := filepath.Join(base, "site", "app", "public")
	content := filepath.Join(webroot, "wp-content")
	// Stock WordPress content is replaceable; an existing link to the repo is kept.
	mkfiles(t, content, "themes/twentytwentyfive/style.css", "themes/index.php", "plugins/akismet/a.php", "plugins/hello.php", "client-mu-plugins/")
	if err := os.Symlink(filepath.Join(repo, "vip-config"), filepath.Join(content, "vip-config")); err != nil {
		t.Fatal(err)
	}
	a := &App{Cwd: base}
	p, err := a.planVIP(webroot, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.links) != 4 || len(p.remove) != 3 || len(p.relink) != 0 {
		t.Fatalf("plan: links=%v remove=%v relink=%v", p.links, p.remove, p.relink)
	}

	// User code in a folder the repository would replace is refused.
	mkfiles(t, content, "plugins/mine/mine.php")
	if _, err := a.planVIP(webroot, repo); !errs.Is(err, errs.Conflict) || !strings.Contains(err.Error(), "mine") {
		t.Fatalf("want conflict naming the plugin, got %v", err)
	}

	// Not a VIP repository.
	if _, err := a.planVIP(webroot, filepath.Join(base, "site")); !errs.Is(err, errs.InvalidInput) {
		t.Fatalf("want invalid input, got %v", err)
	}
	if _, err := a.planVIP(webroot, filepath.Join(base, "missing")); !errs.Is(err, errs.NotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	if p, err := a.planVIP(webroot, ""); err != nil || len(p.links) != 0 {
		t.Fatalf("no repo: %+v %v", p, err)
	}
}

func TestMoveAsideAndRestore(t *testing.T) {
	dir := t.TempDir()
	mu := filepath.Join(dir, "mu-plugins")
	mkfiles(t, dir, "mu-plugins/wpf.php")
	if only, err := onlyWPFMUPlugins(mu); err != nil || !only {
		t.Fatalf("only wpf.php: %v %v", only, err)
	}
	mkfiles(t, dir, "mu-plugins/loader.php")
	if only, _ := onlyWPFMUPlugins(mu); only {
		t.Fatal("user mu-plugin not detected")
	}
	backup, err := moveAside(mu)
	if err != nil || backup != mu+preVIPSuffix {
		t.Fatalf("moveAside: %q %v", backup, err)
	}
	mkfiles(t, dir, "mu-plugins/vip.php")
	if err := restoreAside(mu); err == nil {
		t.Fatal("restore must not overwrite an existing directory")
	}
	if err := os.RemoveAll(mu); err != nil {
		t.Fatal(err)
	}
	if err := restoreAside(mu); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(mu, "loader.php")); err != nil {
		t.Fatal("user mu-plugin not restored")
	}
	if err := restoreAside(mu); err != nil {
		t.Fatal("restore without a backup is a no-op")
	}
}
