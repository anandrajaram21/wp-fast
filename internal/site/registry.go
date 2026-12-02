package site

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
)

type registryFile struct {
	Version int     `json:"version"`
	Sites   []Entry `json:"sites"`
}

// Registry is the on-disk list of sites known to this machine.
type Registry struct {
	path string
}

// NewRegistry returns a registry backed by the given file.
func NewRegistry(path string) *Registry { return &Registry{path: path} }

// List returns all entries sorted by name.
func (r *Registry) List() ([]Entry, error) {
	f, err := r.read()
	if err != nil {
		return nil, err
	}
	return f.Sites, nil
}

func (r *Registry) read() (*registryFile, error) {
	f := &registryFile{Version: 1}
	if err := fsutil.ReadJSON(r.path, f); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	sort.Slice(f.Sites, func(i, j int) bool { return f.Sites[i].Name < f.Sites[j].Name })
	return f, nil
}

// Update applies fn to the entry list under an exclusive lock and persists the result.
func (r *Registry) Update(ctx context.Context, fn func(entries []Entry) ([]Entry, error)) error {
	lock, err := fsutil.AcquireLock(ctx, r.path+".lock")
	if err != nil {
		return err
	}
	defer lock.Release()
	f, err := r.read()
	if err != nil {
		return err
	}
	sites, err := fn(f.Sites)
	if err != nil {
		return err
	}
	f.Sites = sites
	sort.Slice(f.Sites, func(i, j int) bool { return f.Sites[i].Name < f.Sites[j].Name })
	return fsutil.WriteJSON(r.path, f, 0o644)
}

// Add registers a new entry, assigning an id and a free database port. Name, domain
// and path must be unique.
func (r *Registry) Add(ctx context.Context, e Entry, firstPort int) (Entry, error) {
	err := r.Update(ctx, func(entries []Entry) ([]Entry, error) {
		used := map[int]bool{}
		for _, x := range entries {
			switch {
			case x.Name == e.Name:
				return nil, errs.New(errs.Conflict, "a site named %q already exists at %s", e.Name, x.Path).WithHint("pick another name with --name, or delete the old site")
			case x.Domain == e.Domain:
				return nil, errs.New(errs.Conflict, "domain %s is already used by site %q", e.Domain, x.Name).WithHint("pick another domain with --domain")
			case x.Path == e.Path:
				return nil, errs.New(errs.Conflict, "%s is already registered as site %q", e.Path, x.Name)
			}
			used[x.DBPort] = true
		}
		if e.ID == "" {
			e.ID = newID()
		}
		if e.DBPort == 0 {
			p := firstPort
			for used[p] {
				p++
			}
			e.DBPort = p
		}
		return append(entries, e), nil
	})
	return e, err
}

// Remove unregisters the entry with the given id.
func (r *Registry) Remove(ctx context.Context, id string) error {
	return r.Update(ctx, func(entries []Entry) ([]Entry, error) {
		out := entries[:0]
		for _, x := range entries {
			if x.ID != id {
				out = append(out, x)
			}
		}
		return out, nil
	})
}

// Put replaces the entry with the same id.
func (r *Registry) Put(ctx context.Context, e Entry) error {
	return r.Update(ctx, func(entries []Entry) ([]Entry, error) {
		for i, x := range entries {
			if x.ID != e.ID && (x.Name == e.Name || x.Domain == e.Domain) {
				return nil, errs.New(errs.Conflict, "name or domain already used by site %q", x.Name)
			}
			if x.ID == e.ID {
				entries[i] = e
			}
		}
		return entries, nil
	})
}

// Find locates a site by id, name, domain, or path. An empty query resolves the site
// containing cwd. Only the registry is consulted; use Load to read the manifest.
func (r *Registry) Find(query, cwd string) (Entry, error) {
	entries, err := r.List()
	if err != nil {
		return Entry{}, err
	}
	if query == "" {
		if e, ok := containing(entries, cwd); ok {
			return e, nil
		}
		return Entry{}, errs.New(errs.Usage, "no site given and %s is not inside a site", cwd).WithHint("pass a site name, or cd into a site directory (see `wpf list`)")
	}
	q := strings.ToLower(strings.TrimSuffix(query, "/"))
	for _, e := range entries {
		if e.ID == q || e.Name == q || e.Domain == q || "www."+e.Domain == q {
			return e, nil
		}
	}
	// Path lookup only for things that are unambiguously paths and exist, so a mistyped or
	// already-deleted domain ("old.local") never falls back to the site containing cwd.
	if looksLikePath(query) {
		p := query
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		if _, err := os.Stat(p); err == nil {
			if e, ok := containing(entries, p); ok {
				return e, nil
			}
		}
	}
	return Entry{}, errs.New(errs.NotFound, "site %q not found", query).WithHint("run `wpf list` to see sites")
}

func looksLikePath(q string) bool {
	return q == "." || q == ".." || strings.HasPrefix(q, "/") || strings.HasPrefix(q, "./") || strings.HasPrefix(q, "../") || strings.HasPrefix(q, "~/")
}

// containing returns the entry whose path contains dir (deepest match).
func containing(entries []Entry, dir string) (Entry, bool) {
	dir = canonical(dir)
	var best Entry
	found := false
	for _, e := range entries {
		p := canonical(e.Path)
		if dir == p || strings.HasPrefix(dir, p+string(filepath.Separator)) {
			if !found || len(p) > len(best.Path) {
				best, found = e, true
			}
		}
	}
	return best, found
}

func canonical(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	return filepath.Clean(p)
}

func newID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
