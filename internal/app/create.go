package app

import (
	"context"
	"errors"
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
	// VIP makes a WordPress VIP site (implied by VIPRepo and VIPMUPlugins).
	VIP bool `json:"vip,omitempty"`
	// VIPRepo is a VIP application repository whose themes, plugins, client-mu-plugins,
	// vip-config, images, languages and private directories are linked into wp-content.
	VIPRepo string `json:"vip_repo,omitempty"`
	// VIPMUPlugins is the vip-go-mu-plugins-built branch, tag or commit (default master).
	VIPMUPlugins string `json:"vip_mu_plugins,omitempty"`
}

func (o CreateOptions) wantsVIP() bool { return o.VIP || o.VIPRepo != "" || o.VIPMUPlugins != "" }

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

func isReservedName(name string) bool {
	switch name {
	case "mailpit", "wpf":
		return true
	}
	return false
}

// Create makes a new site: directory layout, WordPress core, database, install, and start.
func (a *App) Create(ctx context.Context, o CreateOptions) (*CreateResult, error) {
	started := time.Now()
	dir, m, sqlPath, err := a.planSite(o)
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
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	entry, layoutWarnings, layoutErr := a.layoutSite(ctx, dir, m, o)
	if layoutErr != nil {
		if createdDir {
			_ = os.RemoveAll(dir)
		}
		return nil, layoutErr
	}
	s, err := site.Load(entry)
	if err != nil {
		_ = a.Registry.Remove(context.Background(), entry.ID)
		if createdDir {
			_ = os.RemoveAll(dir)
		}
		return nil, err
	}
	res := &CreateResult{Warnings: layoutWarnings}
	fail := func(err error) (*CreateResult, error) {
		// Roll back registration and clean up newly created directories on failure.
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

	if sqlPath != "" {
		a.Logf("importing %s", sqlPath)
		if err := a.importSQL(ctx, s, p, sqlPath, nil); err != nil {
			return fail(err)
		}
		if w := a.rewriteURLsAfterImport(ctx, s, cli); w != "" {
			res.Warnings = append(res.Warnings, w)
		}
		if s.Manifest.Multisite != "" {
			if cfgPath := wp.ConfigPath(s.WebRoot()); cfgPath != "" {
				if err := wp.UpdateMultisiteDomain(cfgPath, s.Manifest.Domain); err != nil {
					res.Warnings = append(res.Warnings, "update multisite domain: "+err.Error())
				}
			}
		}
	} else if wp.IsInstalled(s.WebRoot()) {
		if _, err := cli.Run(ctx, "core", "is-installed"); err != nil {
			if ctx.Err() != nil {
				return fail(ctx.Err())
			}
			creds := a.credentials(o)
			if s.Manifest.IsVIP() && o.AdminUser == "" && creds.User == "admin" {
				creds.User = vipAdminUser // VIP's mu-plugins forbid the login "admin"
			}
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
		if link, _, err := a.loginLink(s, "", ""); err == nil {
			res.LoginURL = link
		} else {
			res.Warnings = append(res.Warnings, "login link: "+err.Error())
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

// planSite validates options and computes the target directory, manifest, and resolved SQL path.
func (a *App) planSite(o CreateOptions) (string, *site.Manifest, string, error) {
	dir := o.Dir
	if dir == "" {
		if o.Name == "" {
			return "", nil, "", errs.New(errs.Usage, "a site name or directory is required").WithHint("e.g. `wpf create mysite` or `wpf init` inside an empty directory")
		}
		dir = filepath.Join(a.Cwd, o.Name)
	}
	dir = canonicalPath(a.expandPath(dir))

	sqlPath := ""
	if o.SQL != "" {
		if o.SQL == "-" {
			return "", nil, "", errs.New(errs.InvalidInput, "--sql does not accept stdin ('-')").WithHint("pass a path to a .sql or .sql.gz file")
		}
		sqlPath = a.expandPath(o.SQL)
		if _, err := os.Stat(sqlPath); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", nil, "", errs.Wrap(err, errs.NotFound, "SQL file %s not found", o.SQL)
			}
			return "", nil, "", errs.Wrap(err, errs.InvalidInput, "open SQL file %s", o.SQL)
		}
	}

	name := o.Name
	if name == "" {
		name = site.Slugify(filepath.Base(dir))
	}
	if !site.ValidName(name) {
		return "", nil, "", errs.New(errs.InvalidInput, "invalid site name %q", name).WithHint("use lowercase letters, digits and dashes, e.g. %s", site.Slugify(name))
	}
	if isReservedName(name) {
		return "", nil, "", errs.New(errs.InvalidInput, "%q is reserved", name).WithHint("pick another name")
	}

	if err := a.checkSiteDir(dir); err != nil {
		return "", nil, "", err
	}
	if fsutil.Exists(filepath.Join(dir, site.ManifestFile)) && !o.Adopt {
		return "", nil, "", errs.New(errs.Conflict, "%s already contains a wpf site", dir).WithHint("use `wpf init` inside it to register it on this machine")
	}
	webroot := site.DefaultWebRoot
	var m *site.Manifest
	if o.Adopt {
		switch {
		case wp.IsInstalled(filepath.Join(dir, site.DefaultWebRoot)):
		case wp.IsInstalled(dir):
			webroot = "."
		}
		existing, err := site.ReadManifest(dir)
		if err == nil {
			merged, merr := a.mergeManifest(existing, o)
			if merr != nil {
				return "", nil, "", merr
			}
			m = merged
		} else if !errs.Is(err, errs.NotFound) {
			return "", nil, "", err
		}
	} else if empty, err := fsutil.IsDirEmpty(dir); err != nil {
		return "", nil, "", err
	} else if !empty {
		return "", nil, "", errs.New(errs.Conflict, "%s is not empty", dir).WithHint("choose a new directory, or run `wpf init` inside it to turn existing files into a site")
	}

	if m == nil {
		m = &site.Manifest{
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
			return "", nil, "", err
		}
		m.Database = spec
	}

	if o.wantsVIP() {
		m.Platform = site.PlatformVIP
	}
	if m.IsVIP() && strings.EqualFold(o.AdminUser, "admin") {
		return "", nil, "", errs.New(errs.InvalidInput, "WordPress VIP does not allow the username \"admin\"").WithHint("omit --admin-user to use %s, or pick another name", vipAdminUser)
	}
	if isReservedName(m.Name) {
		return "", nil, "", errs.New(errs.InvalidInput, "%q is reserved", m.Name).WithHint("pick another name")
	}
	if err := validateVersions(m); err != nil {
		return "", nil, "", err
	}
	return dir, m, sqlPath, m.Validate()
}

// mergeManifest applies explicit options on top of an existing manifest (adopting a cloned repo).
func (a *App) mergeManifest(m *site.Manifest, o CreateOptions) (*site.Manifest, error) {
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
	if o.Multisite != "" {
		m.Multisite = o.Multisite
	}
	if o.Database != "" {
		spec, err := site.ParseDatabaseSpec(o.Database)
		if err != nil {
			return nil, err
		}
		m.Database = spec
	}
	return m, nil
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
func (a *App) layoutSite(ctx context.Context, dir string, m *site.Manifest, o CreateOptions) (site.Entry, []string, error) {
	warnings, err := a.layoutFiles(ctx, dir, m, o)
	if err != nil {
		return site.Entry{}, warnings, err
	}
	entry, err := a.Registry.Add(ctx, site.Entry{Name: m.Name, Domain: m.Domain, Path: dir, CreatedAt: time.Now().UTC()}, a.Config.FirstDBPort)
	return entry, warnings, err
}

func (a *App) layoutFiles(ctx context.Context, dir string, m *site.Manifest, o CreateOptions) ([]string, error) {
	var warnings []string
	webroot := filepath.Join(dir, m.WebRoot)
	for _, d := range []string{dir, filepath.Join(dir, "conf", "php"), filepath.Join(dir, "conf", "mysql"), filepath.Join(dir, "logs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	if !wp.IsInstalled(webroot) {
		core, version, err := a.Runtimes.WordPress(ctx, o.WordPress)
		if err != nil {
			return nil, err
		}
		a.Logf("copying WordPress %s", version)
		empty, err := fsutil.IsDirEmpty(webroot)
		if err != nil {
			return nil, errs.Wrap(err, errs.Internal, "check webroot %s", webroot)
		}
		if empty && (os.Remove(webroot) == nil || !fsutil.Exists(webroot)) {
			if err := fsutil.CopyTree(core, webroot); err != nil {
				return nil, errs.Wrap(err, errs.Internal, "copy WordPress core")
			}
		} else if err := fsutil.CopyTreeInto(core, webroot); err != nil {
			return nil, errs.Wrap(err, errs.Internal, "copy WordPress core")
		}
	}
	if cfgPath := wp.ConfigPath(webroot); cfgPath != "" {
		if _, err := wp.PatchDBSettings(cfgPath); err != nil {
			return nil, errs.Wrap(err, errs.Internal, "update wp-config.php")
		}
	} else if _, err := wp.WriteConfig(webroot, wp.ConfigOptions{TablePrefix: o.TablePrefix}); err != nil {
		return nil, err
	}
	if m.IsVIP() {
		plan, err := a.planVIP(webroot, o.VIPRepo)
		if err != nil {
			return nil, err
		}
		w, err := a.applyVIP(ctx, dir, m, plan, o.VIPMUPlugins)
		warnings = append(warnings, w...)
		if err != nil {
			return warnings, err
		}
	}
	if err := wp.InstallMUPlugin(webroot); err != nil {
		return warnings, err
	}
	if err := writeSiteGitignore(dir); err != nil {
		return warnings, err
	}
	return warnings, site.WriteManifest(dir, m)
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
		return fsutil.WriteFileAtomic(p, append(b, []byte("\n"+siteGitignore)...), 0o644)
	}
	return fsutil.WriteFileAtomic(p, []byte(siteGitignore), 0o644)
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
	if s.Manifest.IsVIP() {
		// VIP's mu-plugins can veto users (illegal_user_logins) while `wp core install` still succeeds.
		if _, err := cli.Run(ctx, "user", "get", c.User, "--field=ID"); err != nil {
			return errs.New(errs.ProcessFailed, "WordPress was installed but the admin user %q was not created", c.User).WithHint("pick another --admin-user; VIP's mu-plugins reject some logins")
		}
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
// deletes its directory: the filesystem root, the home directory or any of its ancestors,
// wpf's own state home (~/.wpf), and directories that contain or are inside another site.
func (a *App) checkSiteDir(dir string) error {
	dir = canonicalPath(dir)
	if a.isProtectedDir(dir) {
		return errs.New(errs.InvalidInput, "refusing to use %s as a site directory", dir).WithHint("create the site in its own directory, e.g. `wpf create mysite`")
	}
	entries, err := a.Registry.List()
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := canonicalPath(e.Path)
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

func (a *App) isProtectedDir(dir string) bool {
	if dir == "/" {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		home = canonicalPath(home)
		if dir == home || strings.HasPrefix(home, dir+string(filepath.Separator)) {
			return true
		}
	}
	if a.Paths.Home != "" {
		wpfHome := canonicalPath(a.Paths.Home)
		if dir == wpfHome ||
			strings.HasPrefix(dir, wpfHome+string(filepath.Separator)) ||
			strings.HasPrefix(wpfHome, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
