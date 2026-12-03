package app

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/wp"
)

// archiveSQL is the dump location inside exported archives.
const archiveSQL = "app/sql/local.sql"

const (
	maxImportFiles      = 250_000
	maxImportTotalBytes = 10 << 30 // 10 GiB total
)

// ExportSite writes a portable zip of the site: manifest, files and a fresh database dump.
func (a *App) ExportSite(ctx context.Context, query, out string) (*ExportResult, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if out == "" {
		out = filepath.Join(a.Cwd, fmt.Sprintf("%s-%s.zip", s.Name, time.Now().UTC().Format("20060102-150405")))
	} else {
		out = a.expandPath(out)
	}
	return a.exportTo(ctx, s, out)
}

func (a *App) exportTo(ctx context.Context, s *site.Site, out string) (*ExportResult, error) {
	if err := a.ensureRunning(ctx, s); err != nil {
		return nil, err
	}
	p, err := a.prepare(ctx, s.Manifest)
	if err != nil {
		return nil, err
	}
	// All scratch files live outside the site so the walk below can never include them, and
	// the site's own app/sql files are never touched.
	work, err := os.MkdirTemp(a.Paths.Run(), "export-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	sqlPath := filepath.Join(work, "local.sql")
	a.Logf("dumping database")
	if _, err := a.dump(ctx, s, p, sqlPath, nil); err != nil {
		return nil, err
	}

	a.Logf("writing %s", out)
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return nil, err
	}
	canonOut := canonicalPath(out)
	// VIP's platform mu-plugins (~1 GB) are re-installed from wpf.json's pinned commit on import.
	skipMU := ""
	if s.Manifest.IsVIP() && wp.VIPMUPluginsCommit(s.WebRoot()) != "" {
		skipMU = wp.MUPluginsDir(s.WebRoot())
	}
	tmp := filepath.Join(work, "site.zip")
	f, err := os.Create(tmp)
	if err != nil {
		return nil, err
	}
	zw := zip.NewWriter(f)
	err = addZipFile(zw, sqlPath, archiveSQL)
	if err == nil {
		err = filepath.WalkDir(s.Path, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rel, rerr := filepath.Rel(s.Path, path)
			if rerr != nil {
				return rerr
			}
			if rel == "." {
				return nil
			}
			slash := filepath.ToSlash(rel)
			top := strings.SplitN(slash, "/", 2)[0]
			if top == ".wpf" || top == "logs" || top == ".git" || slash == "app/sql" || canonicalPath(path) == canonOut || path == skipMU {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			return addZipFile(zw, path, slash)
		})
	}
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	if err := moveFile(tmp, out); err != nil {
		return nil, err
	}
	fi, err := os.Stat(out)
	if err != nil {
		return nil, err
	}
	return &ExportResult{File: out, Bytes: fi.Size()}, nil
}

func moveFile(src, dst string) error {
	err := os.Rename(src, dst)
	if err == nil {
		return nil
	}
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	// Different filesystem: copy into a unique temp file next to dst, then rename.
	tf, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	tmpDst := tf.Name()
	_ = tf.Close()
	defer os.Remove(tmpDst) //nolint:errcheck
	if err := fsutil.CopyFile(src, tmpDst, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpDst, dst)
}

func addZipFile(zw *zip.Writer, path, name string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	h, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	h.Name = name
	h.Method = zip.Deflate
	w, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	_, err = io.Copy(w, src)
	return err
}

// ImportOptions configures ImportSite.
type ImportOptions struct {
	Source string // .zip archive or directory containing a WordPress site
	// ParentDir, when Dir is empty, places the site at ParentDir/<name> once the name is
	// known (it may be derived from the source). Empty means the current directory.
	ParentDir string
	CreateOptions
}

// ImportSite creates a new site from an archive or directory (a wpf export, a plain WordPress
// backup, or any folder with WordPress files plus an optional .sql dump).
func (a *App) ImportSite(ctx context.Context, o ImportOptions) (*CreateResult, error) {
	if strings.TrimSpace(o.Source) == "" {
		return nil, errs.New(errs.Usage, "an import source (zip archive or directory) is required")
	}
	src := a.expandPath(o.Source)
	fi, err := os.Stat(src)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errs.Wrap(err, errs.NotFound, "open %s", o.Source)
		}
		return nil, errs.Wrap(err, errs.InvalidInput, "open %s", o.Source)
	}
	staging, err := os.MkdirTemp(a.Paths.Run(), "import-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)

	if fi.IsDir() {
		a.Logf("copying %s", src)
		if err := copyImportDir(ctx, src, staging, a.Logf); err != nil {
			return nil, err
		}
	} else {
		a.Logf("extracting %s", filepath.Base(src))
		if err := unzip(ctx, src, staging); err != nil {
			return nil, errs.Wrap(err, errs.InvalidInput, "extract %s", o.Source)
		}
	}
	root, err := findSiteRoot(staging)
	if err != nil {
		return nil, err
	}
	sqlFile := findSQL(root)

	co := o.CreateOptions
	var existing *site.Manifest
	if m, err := site.ReadManifest(root); err == nil {
		existing = m
		_ = os.Remove(filepath.Join(root, site.ManifestFile)) // re-written by Create with the new name/domain
	} else if !errs.Is(err, errs.NotFound) {
		return nil, err
	}
	if co.Name == "" && co.Dir == "" {
		if existing != nil {
			co.Name = existing.Name
		} else {
			co.Name = site.Slugify(strings.TrimSuffix(filepath.Base(src), filepath.Ext(src)))
		}
	}
	if co.Dir == "" && o.ParentDir != "" && co.Name != "" {
		co.Dir = filepath.Join(o.ParentDir, co.Name)
	}
	if existing != nil {
		if co.PHP == "" {
			co.PHP = existing.PHP
		}
		if co.Database == "" {
			co.Database = existing.Database.String()
		}
		if co.Multisite == "" {
			co.Multisite = existing.Multisite
		}
		if existing.IsVIP() {
			co.VIP = true
			if co.VIPMUPlugins == "" && existing.VIP != nil {
				co.VIPMUPlugins = existing.VIP.MUPlugins
			}
		}
	}
	dir, _, _, err := a.planSite(co)
	if err != nil {
		return nil, err
	}
	empty, err := fsutil.IsDirEmpty(dir)
	if err != nil {
		return nil, err
	}
	if !empty {
		return nil, errs.New(errs.Conflict, "%s is not empty", dir).WithHint("pass --dir to choose another location")
	}
	cleanup, err := claimSiteDir(dir)
	if err != nil {
		return nil, err
	}

	// Normalize into the standard layout: <dir>/app/public holds WordPress.
	webroot := filepath.Join(dir, site.DefaultWebRoot)
	if err := os.MkdirAll(filepath.Dir(webroot), 0o755); err != nil {
		cleanup()
		return nil, err
	}
	wpRoot := root
	if wp.IsInstalled(filepath.Join(root, site.DefaultWebRoot)) {
		wpRoot = filepath.Join(root, site.DefaultWebRoot)
	}
	if err := fsutil.CopyTree(wpRoot, webroot); err != nil {
		cleanup()
		return nil, err
	}
	if wpRoot != root { // keep sibling project files (conf/, README, etc.)
		entries, err := os.ReadDir(root)
		if err != nil {
			cleanup()
			return nil, err
		}
		for _, e := range entries {
			switch e.Name() {
			case "app", ".wpf", "logs", "AGENTS.md":
				// Skip runtime dirs and stale generated AGENTS.md (re-generated by Create with new URL).
				continue
			}
			if err := fsutil.CopyTree(filepath.Join(root, e.Name()), filepath.Join(dir, e.Name())); err != nil {
				cleanup()
				return nil, err
			}
		}
	}
	if sqlFile != "" {
		keep := filepath.Join(a.Paths.Run(), filepath.Base(staging)+"-"+filepath.Base(sqlFile))
		if err := moveFile(sqlFile, keep); err != nil {
			cleanup()
			return nil, errs.Wrap(err, errs.Internal, "stage SQL dump %s", filepath.Base(sqlFile))
		}
		defer os.Remove(keep)
		co.SQL = keep
		// Only delete the SQL file from webroot if it lived directly inside wpRoot.
		if canonicalPath(filepath.Dir(sqlFile)) == canonicalPath(wpRoot) {
			_ = os.Remove(filepath.Join(webroot, filepath.Base(sqlFile)))
		}
	}
	co.Dir, co.Adopt = dir, true
	res, err := a.Create(ctx, co)
	if err != nil {
		cleanup()
		return nil, err
	}
	return res, nil
}

// claimSiteDir creates dir, or accepts it when it already exists and is empty. The
// returned cleanup undoes the claim after a failure: it removes dir if it was created
// here, and otherwise removes everything placed inside it (it was empty beforehand).
func claimSiteDir(dir string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o755); err == nil {
		return func() { _ = os.RemoveAll(dir) }, nil
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	empty, err := fsutil.IsDirEmpty(dir)
	if err != nil {
		return nil, err
	}
	if !empty {
		return nil, errs.New(errs.Conflict, "%s is not empty", dir).WithHint("pass --dir to choose another location")
	}
	return func() {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}, nil
}

// copyImportDir copies a local directory into staging. src may itself be a symlink to the
// site folder. Symlinks inside it that are broken or point outside src (e.g. a plugin linked
// from a separate checkout) are skipped with a warning rather than copied.
func copyImportDir(ctx context.Context, src, dst string, logf func(string, ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if resolved, err := filepath.EvalSymlinks(src); err == nil {
		src = resolved
	}
	canonSrc := canonicalPath(src)
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case info.Mode()&os.ModeSymlink != 0:
			resolved, rerr := filepath.EvalSymlinks(path)
			if rerr != nil {
				logf("warning: skipping broken symlink %s (%v)", rel, rerr)
				return nil //nolint:nilerr // a dangling link is skipped, not fatal
			}
			resolved = canonicalPath(resolved)
			if resolved != canonSrc && !strings.HasPrefix(resolved, canonSrc+string(filepath.Separator)) {
				logf("warning: skipping symlink %s (points outside the import source, to %s)", rel, resolved)
				return nil
			}
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target) //nolint:gosec // G122: symlink target escape already validated above
		case info.Mode().IsRegular():
			return fsutil.CopyFile(path, target, info.Mode().Perm())
		default:
			return nil
		}
	})
}

func unzip(ctx context.Context, archive, dest string) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()
	if len(zr.File) > maxImportFiles {
		return fmt.Errorf("archive exceeds maximum entry count (%d)", maxImportFiles)
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	var totalBytes int64
	for _, f := range zr.File {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slash := filepath.ToSlash(f.Name)
		if strings.HasPrefix(slash, "__MACOSX/") || slash == "__MACOSX" {
			continue
		}
		if strings.HasPrefix(slash, "/") {
			return fmt.Errorf("archive entry %q is absolute", f.Name)
		}
		name := filepath.Clean(filepath.FromSlash(slash))
		if name == "." {
			continue
		}
		if !filepath.IsLocal(name) {
			return fmt.Errorf("archive entry %q escapes destination", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := root.MkdirAll(name, 0o755); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}
		if dir := filepath.Dir(name); dir != "." {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		_ = root.Remove(name)
		out, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = rc.Close()
			return err
		}
		rem := maxImportTotalBytes - totalBytes
		if rem < 0 {
			_ = out.Close()
			_ = rc.Close()
			return fmt.Errorf("archive exceeds maximum extracted size (%d bytes)", maxImportTotalBytes)
		}
		n, err := io.Copy(out, io.LimitReader(rc, rem+1))
		_ = rc.Close()
		if err == nil && n > rem {
			err = fmt.Errorf("archive exceeds maximum extracted size (%d bytes)", maxImportTotalBytes)
		}
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		totalBytes += n
	}
	return nil
}

// findSiteRoot finds the directory that holds the site (descending through single wrapper dirs).
func findSiteRoot(dir string) (string, error) {
	for i := 0; i < 4; i++ {
		if wp.IsInstalled(dir) || wp.IsInstalled(filepath.Join(dir, site.DefaultWebRoot)) || fsutil.Exists(filepath.Join(dir, "wp-content")) {
			return dir, nil
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return "", err
		}
		var dirs []string
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && e.Name() != "__MACOSX" {
				dirs = append(dirs, e.Name())
			}
		}
		if len(dirs) != 1 {
			break
		}
		dir = filepath.Join(dir, dirs[0])
	}
	return "", errs.New(errs.InvalidInput, "no WordPress site found in the import source").WithHint("expected WordPress files (wp-includes/, wp-content/) or an app/public directory")
}

// findSQL locates a database dump in common places.
func findSQL(root string) string {
	var candidates []string
	for _, dir := range []string{filepath.Join(root, "app", "sql"), root, filepath.Join(root, site.DefaultWebRoot), filepath.Join(root, "sql")} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			n := e.Name()
			if !e.IsDir() && (strings.HasSuffix(n, ".sql") || strings.HasSuffix(n, ".sql.gz")) {
				candidates = append(candidates, filepath.Join(dir, n))
			}
		}
		if len(candidates) > 0 {
			break
		}
	}
	sort.Strings(candidates)
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0]
}

// CloneSite duplicates a site (files + database) under a new name and domain. Files are
// copied with copy-on-write clones where the filesystem supports it, so this is fast even
// for large sites.
func (a *App) CloneSite(ctx context.Context, query string, o CreateOptions) (*CreateResult, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if o.Name == "" {
		return nil, errs.New(errs.Usage, "a name for the clone is required").WithHint("e.g. `wpf clone %s %s-staging`", s.Name, s.Name)
	}
	if o.Dir == "" {
		o.Dir = filepath.Join(filepath.Dir(s.Path), o.Name)
	}
	if o.PHP == "" {
		o.PHP = s.Manifest.PHP
	}
	if o.Database == "" {
		o.Database = s.Manifest.Database.String()
	}
	if o.HTTPS == nil {
		h := s.Manifest.HTTPS
		o.HTTPS = &h
	}
	o.Multisite = s.Manifest.Multisite
	if s.Manifest.IsVIP() {
		o.VIP = true
		if s.Manifest.VIP != nil {
			o.VIPMUPlugins = s.Manifest.VIP.MUPlugins
			if r := s.Manifest.VIP.Repo; r != "" && o.VIPRepo == "" {
				if !filepath.IsAbs(r) {
					r = filepath.Join(s.Path, r)
				}
				o.VIPRepo = r
			}
		}
	}
	dir, _, _, err := a.planSite(o)
	if err != nil {
		return nil, err
	}

	if err := a.ensureRunning(ctx, s); err != nil {
		return nil, err
	}
	p, err := a.prepare(ctx, s.Manifest)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(a.Paths.Run(), "clone-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	dump := filepath.Join(tmp, "clone.sql")
	a.Logf("dumping %s database", s.Name)
	if _, err := a.dump(ctx, s, p, dump, nil); err != nil {
		return nil, err
	}

	a.Logf("copying files")
	cleanup, err := claimSiteDir(dir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.Path)
	if err != nil {
		cleanup()
		return nil, err
	}
	for _, e := range entries {
		switch e.Name() {
		case ".wpf", "logs", site.ManifestFile, "AGENTS.md":
			// Skip runtime state, old manifest, and AGENTS.md (re-generated with the clone's URL).
			continue
		}
		if err := fsutil.CopyTree(filepath.Join(s.Path, e.Name()), filepath.Join(dir, e.Name())); err != nil {
			cleanup()
			return nil, err
		}
	}
	o.Dir, o.Adopt, o.SQL = dir, true, dump
	res, err := a.Create(ctx, o)
	if err != nil {
		cleanup()
		return nil, err
	}
	return res, nil
}

// Blueprint is a saved site template.
type Blueprint struct {
	Name    string    `json:"name"`
	File    string    `json:"file"`
	Bytes   int64     `json:"bytes"`
	Created time.Time `json:"created"`
}

func (a *App) blueprintPath(name string) (string, error) {
	if !site.ValidName(name) {
		return "", errs.New(errs.InvalidInput, "invalid blueprint name %q", name).WithHint("use lowercase letters, digits and dashes")
	}
	return filepath.Join(a.Paths.Blueprints(), name+".zip"), nil
}

// SaveBlueprint saves a site as a reusable template.
func (a *App) SaveBlueprint(ctx context.Context, query, name string) (*Blueprint, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	p, err := a.blueprintPath(name)
	if err != nil {
		return nil, err
	}
	res, err := a.exportTo(ctx, s, p)
	if err != nil {
		return nil, err
	}
	return &Blueprint{Name: name, File: res.File, Bytes: res.Bytes, Created: time.Now().UTC()}, nil
}

// Blueprints lists saved blueprints.
func (a *App) Blueprints() ([]Blueprint, error) {
	entries, err := os.ReadDir(a.Paths.Blueprints())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	out := []Blueprint{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".zip") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Blueprint{Name: strings.TrimSuffix(e.Name(), ".zip"), File: filepath.Join(a.Paths.Blueprints(), e.Name()), Bytes: info.Size(), Created: info.ModTime().UTC()})
	}
	return out, nil
}

// DeleteBlueprint removes a saved blueprint.
func (a *App) DeleteBlueprint(name string) error {
	p, err := a.blueprintPath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errs.New(errs.NotFound, "blueprint %q not found", name).WithHint("see `wpf blueprint list`")
		}
		return errs.Wrap(err, errs.Internal, "delete blueprint %q", name)
	}
	return nil
}

// CreateFromBlueprint creates a site from a blueprint.
func (a *App) CreateFromBlueprint(ctx context.Context, blueprint string, o CreateOptions) (*CreateResult, error) {
	p, err := a.blueprintPath(blueprint)
	if err != nil {
		return nil, err
	}
	if !fsutil.Exists(p) {
		return nil, errs.New(errs.NotFound, "blueprint %q not found", blueprint).WithHint("see `wpf blueprint list`")
	}
	return a.ImportSite(ctx, ImportOptions{Source: p, CreateOptions: o})
}
