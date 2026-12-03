package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anandrajaram21/wp-fast/internal/config"
	"github.com/anandrajaram21/wp-fast/internal/daemon"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/paths"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

func testApp(t *testing.T) *App {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "wpf-app-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	p := paths.Paths{Home: home}
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	return &App{
		Paths:    p,
		Config:   cfg,
		Registry: site.NewRegistry(p.Registry()),
		Daemon:   daemon.NewClient(p),
		URLs:     site.NewURLs(cfg.HTTPPort, cfg.HTTPSPort),
		Cwd:      t.TempDir(),
	}
}

func TestExportAndImportRejectNilStreams(t *testing.T) {
	a := testApp(t)
	ctx := context.Background()
	if _, err := a.ExportDB(ctx, "shop", "-", nil); !errs.Is(err, errs.InvalidInput) {
		t.Fatalf("ExportDB('-', nil) = %v, want invalid_input", err)
	}
	if _, err := a.ImportDB(ctx, "shop", "-", nil, false); !errs.Is(err, errs.InvalidInput) {
		t.Fatalf("ImportDB('-', nil) = %v, want invalid_input", err)
	}
}

func TestLogsValidation(t *testing.T) {
	a := testApp(t)
	if _, err := a.Logs("shop", nil, -1); !errs.Is(err, errs.InvalidInput) {
		t.Fatalf("negative n should return invalid_input, got %v", err)
	}

	siteDir := t.TempDir()
	m := &site.Manifest{Name: "shop", Domain: "shop.local", HTTPS: true, PHP: "8.4", Database: site.DatabaseSpec{Engine: site.EngineMySQL, Version: "8.4"}, WebRoot: site.DefaultWebRoot}
	if err := site.WriteManifest(siteDir, m); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Registry.Add(context.Background(), site.Entry{Name: "shop", Domain: "shop.local", Path: siteDir}, 10000); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := a.FollowLogs(context.Background(), "shop", []string{"bogus"}, &buf); !errs.Is(err, errs.InvalidInput) {
		t.Fatalf("FollowLogs invalid service = %v, want invalid_input", err)
	}
}

func TestInstallAgentFilesAndRefresh(t *testing.T) {
	a := testApp(t)
	siteDir := t.TempDir()
	m := &site.Manifest{Name: "shop", Domain: "shop.local", HTTPS: true, PHP: "8.4", Database: site.DatabaseSpec{Engine: site.EngineMySQL, Version: "8.4"}, WebRoot: site.DefaultWebRoot}
	if err := site.WriteManifest(siteDir, m); err != nil {
		t.Fatal(err)
	}
	e, err := a.Registry.Add(context.Background(), site.Entry{Name: "shop", Domain: "shop.local", Path: siteDir}, 10000)
	if err != nil {
		t.Fatal(err)
	}
	res, err := a.InstallAgentFiles("shop", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Written) != 5 {
		t.Fatalf("expected 5 written entries, got %v", res.Written)
	}
	// Second run without force keeps existing user files + symlink and refreshes SKILL.md.
	res2, err := a.InstallAgentFiles("shop", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Written) != 1 || res2.Written[0] != ".agents/skills/wpf/SKILL.md" {
		t.Fatalf("expected only SKILL.md written, got %v", res2.Written)
	}
	if len(res2.Skipped) != 4 {
		t.Fatalf("expected 4 skipped entries, got %v", res2.Skipped)
	}

	// Refresh updates managed URL line in AGENTS.md without clobbering custom text.
	s, err := site.Load(e)
	if err != nil {
		t.Fatal(err)
	}
	s.Manifest.Domain = "newshop.local"
	a.refreshManagedAgentsMD(s, "https://shop.local")
	b, err := os.ReadFile(filepath.Join(siteDir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "https://newshop.local") {
		t.Fatalf("AGENTS.md URL not refreshed:\n%s", string(b))
	}
}

func TestDeleteMissingSite(t *testing.T) {
	a := testApp(t)
	ctx := context.Background()
	missingDir := filepath.Join(t.TempDir(), "gone")
	if _, err := a.Registry.Add(ctx, site.Entry{Name: "gone", Domain: "gone.local", Path: missingDir}, 10000); err != nil {
		t.Fatal(err)
	}
	res, err := a.Delete(ctx, "gone", true)
	if err != nil {
		t.Fatalf("Delete on missing site should succeed, got: %v", err)
	}
	if res.Name != "gone" || res.FilesDeleted {
		t.Fatalf("unexpected result: %+v", res)
	}
	entries, _ := a.Registry.List()
	if len(entries) != 0 {
		t.Fatalf("expected empty registry after delete, got %+v", entries)
	}
}

func TestCheckSiteDirProtectsWPFHome(t *testing.T) {
	a := testApp(t)
	if err := a.checkSiteDir(filepath.Join(a.Paths.Home, "sub")); !errs.Is(err, errs.InvalidInput) {
		t.Fatalf("expected invalid_input for path inside WPF_HOME, got %v", err)
	}
}

func TestParseTrailingInt(t *testing.T) {
	if got := parseTrailingInt("PHP Notice: something\n42\n"); got != 42 {
		t.Fatalf("got %d, want 42", got)
	}
	if got := parseTrailingInt("0"); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
}

func TestCopyImportDirSymlinks(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "site")
	outside := filepath.Join(base, "plugin")
	for _, d := range []string{filepath.Join(src, "wp-content"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "wp-config.php"), []byte("<?php"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustSymlink := func(target, link string) {
		t.Helper()
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	mustSymlink("wp-config.php", filepath.Join(src, "inside-link"))
	mustSymlink(outside, filepath.Join(src, "wp-content", "plugin"))
	mustSymlink("missing", filepath.Join(src, "broken"))
	latest := filepath.Join(base, "latest")
	mustSymlink(src, latest) // the import source itself is a symlink

	dst := t.TempDir()
	var warnings []string
	logf := func(f string, args ...any) { warnings = append(warnings, f) }
	if err := copyImportDir(context.Background(), latest, dst, logf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "wp-config.php")); err != nil {
		t.Fatalf("files behind a symlinked source were not copied: %v", err)
	}
	if l, err := os.Readlink(filepath.Join(dst, "inside-link")); err != nil || l != "wp-config.php" {
		t.Fatalf("internal symlink not preserved: %q %v", l, err)
	}
	for _, skipped := range []string{"wp-content/plugin", "broken"} {
		if _, err := os.Lstat(filepath.Join(dst, skipped)); !os.IsNotExist(err) {
			t.Errorf("%s should have been skipped", skipped)
		}
	}
	if len(warnings) != 2 {
		t.Errorf("want 2 warnings for skipped symlinks, got %q", warnings)
	}
}

func TestClaimSiteDirCleanup(t *testing.T) {
	base := t.TempDir()

	created := filepath.Join(base, "new")
	cleanup, err := claimSiteDir(created)
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Fatal("a directory created by the claim must be removed")
	}

	existing := filepath.Join(base, "empty")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	cleanup, err = claimSiteDir(existing)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(existing, "app", "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if empty, err := fsutil.IsDirEmpty(existing); err != nil || !empty {
		t.Fatalf("a pre-existing empty directory must be emptied again (empty=%v, err=%v)", empty, err)
	}

	if _, err := claimSiteDir(base); !errs.Is(err, errs.Conflict) {
		t.Fatalf("non-empty directory: err = %v, want conflict", err)
	}
}
