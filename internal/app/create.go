package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/runtime"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/wp"
)

// CreateOptions configures a new site. Zero values fall back to the global config.
type CreateOptions struct {
	Name          string `json:"name,omitempty"`
	Dir           string `json:"dir,omitempty"` // target directory; default ./<name>
	Domain        string `json:"domain,omitempty"`
	PHP           string `json:"php,omitempty"`
	Database      string `json:"database,omitempty"` // engine:version
	HTTPS         *bool  `json:"https,omitempty"`
	Title         string `json:"title,omitempty"`
	AdminUser     string `json:"admin_user,omitempty"`
	AdminPassword string `json:"admin_password,omitempty"`
	AdminEmail    string `json:"admin_email,omitempty"`
	WordPress     string `json:"wordpress,omitempty"` // version or "latest"
	Multisite     string `json:"multisite,omitempty"`
	TablePrefix   string `json:"table_prefix,omitempty"`
	NoStart       bool   `json:"no_start,omitempty"`
	NoAgentFiles  bool   `json:"no_agent_files,omitempty"`
	// Adopt registers an existing directory (with or without WordPress) instead of requiring an empty one.
	Adopt bool `json:"adopt,omitempty"`
	// SQL is a dump to import after the database is created.
	SQL string `json:"sql,omitempty"`
}

// Credentials are the admin login of a newly installed site.
type Credentials struct {
	User     string `json:"user"`
	Password string `json:"password"`
	Email    string `json:"email"`
}

// CreateResult is returned by Create.
type CreateResult struct {
	Site       *SiteInfo    `json:"site"`
	Admin      *Credentials `json:"admin,omitempty"`
	LoginURL   string       `json:"login_url,omitempty"`
	Warnings   []string     `json:"warnings,omitempty"`
	DurationMS int64        `json:"duration_ms"`
}

var reservedNames = map[string]bool{"mailpit": true, "wpf": true}

// Create makes a new site: directory layout, WordPress core, database, install, and start.
func (a *App) Create(ctx context.Context, o CreateOptions) (*CreateResult, error) {
	started := time.Now()
	dir, m, err := a.planSite(o)
	if err != nil {
		return nil, err
	}
	a.Logf("creating %s in %s", m.Name, dir)

	p, err := a.prepare(ctx, m)
	if err != nil {
		return nil, err
	}
	// Claim the directory atomically so a concurrent create can never clean up our site.
	createdDir := false
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o755); err == nil {
		createdDir = true
	} else if !os.IsExist(err) {
		return nil, err
	}
	entry, layoutErr := a.layoutSite(ctx, dir, m, o)
	if layoutErr != nil {
		if createdDir {
			_ = os.RemoveAll(dir)
		}
		return nil, layoutErr
	}
	s, err := site.Load(entry)
	if err != nil {
		return nil, err
	}
	res := &CreateResult{}
	fail := func(err error) (*CreateResult, error) {
		// Leave files for inspection, but don't leave a half-registered site behind.
		_, _ = a.Daemon.StopSite(context.Background(), s.ID)
		_ = a.Registry.Remove(context.Background(), s.ID)
		a.reloadDaemon(context.Background())
		if createdDir {
			_ = os.RemoveAll(dir)
		}
		return nil, err
	}

	warnings, err := a.startSite(ctx, s)
	res.Warnings = append(res.Warnings, warnings...)
	if err != nil {
		return fail(err)
	}
	cli, err := a.wpCLI(ctx, s, p)
	if err != nil {
		return fail(err)
	}

	if o.SQL != "" {
		a.Logf("importing %s", o.SQL)
		if err := a.importSQL(ctx, s, p, o.SQL); err != nil {
			return fail(err)
		}
		if w := a.rewriteURLsAfterImport(ctx, s, cli); w != "" {
			res.Warnings = append(res.Warnings, w)
		}
	} else if wp.IsInstalled(s.WebRoot()) {
		if _, err := cli.Run(ctx, "core", "is-installed"); err != nil {
			creds := a.credentials(o)
			if err := a.installWordPress(ctx, s, cli, o, creds); err != nil {
				return fail(err)
			}
			res.Admin = creds
		}
	}
	if !o.NoAgentFiles {
		if err := a.writeAgentFiles(s); err != nil {
			res.Warnings = append(res.Warnings, "agent files: "+err.Error())
		}
	}
	if res.Admin != nil {
		if link, err := a.loginLink(s, "", ""); err == nil {
			res.LoginURL = link
		}
	}
	if o.NoStart {
		if _, err := a.Daemon.StopSite(ctx, s.ID); err != nil {
			res.Warnings = append(res.Warnings, "stop: "+err.Error())
		}
	}
	res.Site = a.info(ctx, s)
	res.DurationMS = time.Since(started).Milliseconds()
	return res, nil
}

// planSite validates options and computes the target directory and manifest.
func (a *App) planSite(o CreateOptions) (string, *site.Manifest, error) {
	dir := o.Dir
	if dir == "" {
		if o.Name == "" {
			return "", nil, errs.New(errs.Usage, "a site name or directory is required").WithHint("e.g. `wpf create mysite` or `wpf init` inside an empty directory")
		}
		dir = filepath.Join(a.Cwd, o.Name)
	}
	if strings.HasPrefix(dir, "~/") {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, dir[2:])
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(a.Cwd, dir)
	}
	dir = filepath.Clean(dir)
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}

	name := o.Name
	if name == "" {
		name = site.Slugify(filepath.Base(dir))
	}
	if !site.ValidName(name) {
		return "", nil, errs.New(errs.InvalidInput, "invalid site name %q", name).WithHint("use lowercase letters, digits and dashes, e.g. %s", site.Slugify(name))
	}
	if reservedNames[name] {
		return "", nil, errs.New(errs.InvalidInput, "%q is reserved", name).WithHint("pick another name")
	}

	if err := a.checkSiteDir(dir); err != nil {
		return "", nil, err
	}
	if fsutil.Exists(filepath.Join(dir, site.ManifestFile)) && !o.Adopt {
		return "", nil, errs.New(errs.Conflict, "%s already contains a wpf site", dir).WithHint("use `wpf init` inside it to register it on this machine")
	}
	webroot := site.DefaultWebRoot
	if o.Adopt {
		switch {
		case wp.IsInstalled(filepath.Join(dir, site.DefaultWebRoot)):
		case wp.IsInstalled(dir):
			webroot = "."
		}
		if existing, err := site.ReadManifest(dir); err == nil {
			return dir, a.mergeManifest(existing, o), nil
		}
	} else if empty, err := fsutil.IsDirEmpty(dir); err != nil {
		return "", nil, err
	} else if !empty {
		return "", nil, errs.New(errs.Conflict, "%s is not empty", dir).WithHint("choose a new directory, or run `wpf init` inside it to turn existing files into a site")
	}

	m := &site.Manifest{
		Name:      name,
		Domain:    o.Domain,
		HTTPS:     a.Config.HTTPSByDefault(),
		PHP:       o.PHP,
		WebRoot:   webroot,
		Multisite: o.Multisite,
	}
	if m.Domain == "" {
		m.Domain = name + "." + a.Config.TLD
	}
	if o.HTTPS != nil {
		m.HTTPS = *o.HTTPS
	}
	if m.PHP == "" {
		m.PHP = a.Config.DefaultPHP
	}
	dbSpec := o.Database
	if dbSpec == "" {
		dbSpec = a.Config.DefaultDatabase
	}
	spec, err := site.ParseDatabaseSpec(dbSpec)
	if err != nil {
		return "", nil, err
	}
	m.Database = spec
	if err := validateVersions(m); err != nil {
		return "", nil, err
	}
	return dir, m, m.Validate()
}

// mergeManifest applies explicit options on top of an existing manifest (adopting a cloned repo).
func (a *App) mergeManifest(m *site.Manifest, o CreateOptions) *site.Manifest {
	if o.Name != "" {
		m.Name = o.Name
	}
	if o.Domain != "" {
		m.Domain = o.Domain
	}
	if o.PHP != "" {
		m.PHP = o.PHP
	}
	if o.HTTPS != nil {
		m.HTTPS = *o.HTTPS
	}
	if o.Database != "" {
		if spec, err := site.ParseDatabaseSpec(o.Database); err == nil {
			m.Database = spec
		}
	}
	return m
}

func validateVersions(m *site.Manifest) error {
	if _, err := runtime.ResolveVersion(runtime.KindPHP, m.PHP); err != nil {
		return err
	}
	_, err := runtime.ResolveVersion(runtime.Kind(m.Database.Engine), m.Database.Version)
	return err
}

// layoutSite creates directories and files, copies WordPress core, writes wp-config and the
// manifest, and registers the site.
func (a *App) layoutSite(ctx context.Context, dir string, m *site.Manifest, o CreateOptions) (site.Entry, error) {
	webroot := filepath.Join(dir, m.WebRoot)
	for _, d := range []string{dir, filepath.Join(dir, "conf", "php"), filepath.Join(dir, "conf", "mysql"), filepath.Join(dir, "logs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return site.Entry{}, err
		}
	}
	if !wp.IsInstalled(webroot) {
		core, version, err := a.Runtimes.WordPress(ctx, o.WordPress)
		if err != nil {
			return site.Entry{}, err
		}
		a.Logf("copying WordPress %s", version)
		if empty, _ := fsutil.IsDirEmpty(webroot); empty {
			_ = os.Remove(webroot)
			if err := fsutil.CopyTree(core, webroot); err != nil {
				return site.Entry{}, fmt.Errorf("copy WordPress core: %w", err)
			}
		} else if err := fsutil.CopyTreeInto(core, webroot); err != nil {
			return site.Entry{}, fmt.Errorf("copy WordPress core: %w", err)
		}
	}
	if cfgPath := wp.ConfigPath(webroot); cfgPath != "" {
		if _, err := wp.PatchDBSettings(cfgPath); err != nil {
			return site.Entry{}, fmt.Errorf("update wp-config.php: %w", err)
		}
	} else if _, err := wp.WriteConfig(webroot, wp.ConfigOptions{TablePrefix: o.TablePrefix}); err != nil {
		return site.Entry{}, err
	}
	if err := wp.InstallMUPlugin(webroot); err != nil {
		return site.Entry{}, err
	}
	if err := writeSiteGitignore(dir); err != nil {
		return site.Entry{}, err
	}
	if err := site.WriteManifest(dir, m); err != nil {
		return site.Entry{}, err
	}
	return a.Registry.Add(ctx, site.Entry{Name: m.Name, Domain: m.Domain, Path: dir, CreatedAt: time.Now().UTC()}, a.Config.FirstDBPort)
}

const siteGitignore = `# wpf machine-local state (database files) and logs
/.wpf/
/logs/
`

func writeSiteGitignore(dir string) error {
	p := filepath.Join(dir, ".gitignore")
	if fsutil.Exists(p) {
		b, err := os.ReadFile(p)
		if err != nil || strings.Contains(string(b), "/.wpf/") {
			return err
		}
		return os.WriteFile(p, append(b, []byte("\n"+siteGitignore)...), 0o644)
	}
	return os.WriteFile(p, []byte(siteGitignore), 0o644)
}

func (a *App) credentials(o CreateOptions) *Credentials {
	c := &Credentials{User: o.AdminUser, Password: o.AdminPassword, Email: o.AdminEmail}
	if c.User == "" {
		c.User = a.Config.AdminUser
	}
	if c.Password == "" {
		c.Password = a.Config.AdminPassword
	}
	if c.Email == "" {
		c.Email = a.Config.AdminEmail
	}
	return c
}

func (a *App) installWordPress(ctx context.Context, s *site.Site, cli wp.CLI, o CreateOptions, c *Credentials) error {
	title := o.Title
	if title == "" {
		title = s.Name
	}
	a.Logf("installing WordPress")
	args := []string{"core", "install"}
	switch s.Manifest.Multisite {
	case site.MultisiteSubdirectory:
		args = []string{"core", "multisite-install"}
	case site.MultisiteSubdomain:
		args = []string{"core", "multisite-install", "--subdomains"}
	}
	args = append(args,
		"--url="+a.URLs.Home(s),
		"--title="+title,
		"--admin_user="+c.User,
		"--admin_password="+c.Password,
		"--admin_email="+c.Email,
		"--skip-email",
	)
	if s.Manifest.Multisite != "" {
		args = append(args, "--skip-config") // wp-config constants are written below
	}
	if _, err := cli.Run(ctx, args...); err != nil {
		return err
	}
	if s.Manifest.Multisite != "" {
		if err := wp.AddMultisiteConstants(wp.ConfigPath(s.WebRoot()), s.Manifest.Domain, s.Manifest.Multisite == site.MultisiteSubdomain); err != nil {
			return err
		}
	}
	_, err := cli.Run(ctx, "option", "update", "permalink_structure", "/%postname%/")
	return err
}

// checkSiteDir refuses directories that must never become a site, because deleting the site
// deletes its directory: the filesystem root, the home directory or any of its ancestors, and
// directories that contain or are inside another registered site.
func (a *App) checkSiteDir(dir string) error {
	home, _ := os.UserHomeDir()
	if home != "" {
		if r, err := filepath.EvalSymlinks(home); err == nil {
			home = r
		}
	}
	if dir == "/" || dir == home || (home != "" && strings.HasPrefix(home, dir+string(filepath.Separator))) {
		return errs.New(errs.InvalidInput, "refusing to use %s as a site directory", dir).WithHint("create the site in its own directory, e.g. `wpf create mysite`")
	}
	entries, err := a.Registry.List()
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := e.Path
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		switch {
		case p == dir:
			// Re-registering the same directory is reported as a conflict by the registry.
		case strings.HasPrefix(p, dir+string(filepath.Separator)):
			return errs.New(errs.Conflict, "%s contains the site %q", dir, e.Name).WithHint("choose a directory that holds no other site")
		case strings.HasPrefix(dir, p+string(filepath.Separator)):
			return errs.New(errs.Conflict, "%s is inside the site %q", dir, e.Name).WithHint("choose a directory outside other sites")
		}
	}
	return nil
}
