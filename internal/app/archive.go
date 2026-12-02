package app

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/wp"
)

// archiveSQL is the dump location inside exported archives.
const archiveSQL = "app/sql/local.sql"

// ExportSite writes a portable zip of the site: manifest, files and a fresh database dump.
func (a *App) ExportSite(ctx context.Context, query, out string) (*ExportResult, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if out == "" {
		out = filepath.Join(a.Cwd, fmt.Sprintf("%s-%s.zip", s.Name, time.Now().Format("20060102-150405")))
	} else if !filepath.IsAbs(out) {
		out = filepath.Join(a.Cwd, out)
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
			rel, _ := filepath.Rel(s.Path, path)
			if rel == "." {
				return nil
			}
			slash := filepath.ToSlash(rel)
			top := strings.SplitN(slash, "/", 2)[0]
			if top == ".wpf" || top == "logs" || top == ".git" || slash == "app/sql" || path == out {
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
	if err := os.Rename(tmp, out); err != nil {
		// Different filesystem: copy instead.
		if err := fsutil.CopyFile(tmp, out+".tmp", 0o644); err != nil {
			return nil, err
		}
		if err := os.Rename(out+".tmp", out); err != nil {
			return nil, err
		}
	}
	fi, err := os.Stat(out)
	if err != nil {
		return nil, err
	}
	return &ExportResult{File: out, Bytes: fi.Size()}, nil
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
	CreateOptions
}

// ImportSite creates a new site from an archive or directory (a wpf export, a plain WordPress
// backup, or any folder with WordPress files plus an optional .sql dump).
func (a *App) ImportSite(ctx context.Context, o ImportOptions) (*CreateResult, error) {
	src := o.Source
	if !filepath.IsAbs(src) {
		src = filepath.Join(a.Cwd, src)
	}
	fi, err := os.Stat(src)
	if err != nil {
		return nil, errs.Wrap(err, errs.NotFound, "open %s", o.Source)
	}
	staging, err := os.MkdirTemp(a.Paths.Run(), "import-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)

	if fi.IsDir() {
		a.Logf("copying %s", src)
		if err := fsutil.CopyTreeInto(src, staging); err != nil {
			return nil, err
		}
	} else {
		a.Logf("extracting %s", filepath.Base(src))
		if err := unzip(src, staging); err != nil {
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
	}
	if co.Name == "" && co.Dir == "" {
		if existing != nil {
			co.Name = existing.Name
		} else {
			co.Name = site.Slugify(strings.TrimSuffix(filepath.Base(src), filepath.Ext(src)))
		}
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
	}
	dir, _, err := a.planSite(co)
	if err != nil {
		return nil, err
	}
	if empty, _ := fsutil.IsDirEmpty(dir); !empty {
		return nil, errs.New(errs.Conflict, "%s is not empty", dir).WithHint("pass --dir to choose another location")
	}
	// Normalize into the standard layout: <dir>/app/public holds WordPress.
	webroot := filepath.Join(dir, site.DefaultWebRoot)
	if err := os.MkdirAll(filepath.Dir(webroot), 0o755); err != nil {
		return nil, err
	}
	wpRoot := root
	if wp.IsInstalled(filepath.Join(root, site.DefaultWebRoot)) {
		wpRoot = filepath.Join(root, site.DefaultWebRoot)
	}
	if err := fsutil.CopyTree(wpRoot, webroot); err != nil {
		return nil, err
	}
	if wpRoot != root { // keep sibling project files (conf/, README, etc.)
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if e.Name() == "app" || e.Name() == ".wpf" || e.Name() == "logs" {
				continue
			}
			_ = fsutil.CopyTree(filepath.Join(root, e.Name()), filepath.Join(dir, e.Name()))
		}
	}
	if sqlFile != "" {
		keep := filepath.Join(a.Paths.Run(), filepath.Base(staging)+"-"+filepath.Base(sqlFile))
		if err := os.Rename(sqlFile, keep); err == nil {
			defer os.Remove(keep)
			co.SQL = keep
		}
		_ = os.Remove(filepath.Join(webroot, filepath.Base(sqlFile)))
	}
	co.Dir, co.Adopt = dir, true
	res, err := a.Create(ctx, co)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return res, nil
}

func unzip(archive, dest string) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		name := filepath.Clean(filepath.FromSlash(f.Name))
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) || strings.HasPrefix(name, "__MACOSX") {
			continue
		}
		p := filepath.Join(dest, name)
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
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
		return nil, errs.New(errs.Usage, "a name for the clone is required")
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
	dir, _, err := a.planSite(o)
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
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.Path)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		switch e.Name() {
		case ".wpf", "logs", site.ManifestFile:
			continue
		}
		if err := fsutil.CopyTree(filepath.Join(s.Path, e.Name()), filepath.Join(dir, e.Name())); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
	}
	o.Dir, o.Adopt, o.SQL = dir, true, dump
	res, err := a.Create(ctx, o)
	if err != nil {
		_ = os.RemoveAll(dir)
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
		return "", errs.New(errs.InvalidInput, "invalid blueprint name %q", name)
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
	return &Blueprint{Name: name, File: res.File, Bytes: res.Bytes, Created: time.Now()}, nil
}

// Blueprints lists saved blueprints.
func (a *App) Blueprints() ([]Blueprint, error) {
	entries, err := os.ReadDir(a.Paths.Blueprints())
	if err != nil && !os.IsNotExist(err) {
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
		out = append(out, Blueprint{Name: strings.TrimSuffix(e.Name(), ".zip"), File: filepath.Join(a.Paths.Blueprints(), e.Name()), Bytes: info.Size(), Created: info.ModTime()})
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
		return errs.Wrap(err, errs.NotFound, "blueprint %q", name)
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
