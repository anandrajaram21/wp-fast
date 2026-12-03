package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/wp"
)

// vipRepoDirs are the top-level directories of a VIP application repository (vip-go-skeleton);
// each one that exists in the repository is symlinked into wp-content.
var vipRepoDirs = []string{"themes", "plugins", "client-mu-plugins", "vip-config", "images", "languages", "private"}

// vipRequiredDirs must exist in a VIP site's wp-content for VIP's mu-plugins to work.
var vipRequiredDirs = []string{"client-mu-plugins", "vip-config"}

// vipAdminUser is the default admin of VIP sites, as in VIP's dev-env ("admin" is forbidden on VIP).
const vipAdminUser = "vipgo"

// preVIPSuffix names what `set --vip on` moves aside, restored by `set --vip off`.
const preVIPSuffix = ".pre-vip"

// vipPlan is what enabling VIP mode would do, computed before anything changes.
type vipPlan struct {
	webroot string
	repo    string            // canonical VIP repository path, or ""
	links   map[string]string // wp-content entry → absolute repo dir to link
	remove  []string          // stock-only wp-content dirs to delete before linking
	relink  []string          // symlinks pointing elsewhere, replaced
}

// planVIP validates a VIP repository and checks that linking it would not destroy user content.
func (a *App) planVIP(webroot, repo string) (*vipPlan, error) {
	p := &vipPlan{webroot: webroot, links: map[string]string{}}
	if repo == "" {
		return p, nil
	}
	repo = canonicalPath(a.expandPath(repo))
	info, err := os.Stat(repo)
	if err != nil || !info.IsDir() {
		return nil, errs.New(errs.NotFound, "VIP repository %s not found", repo).WithHint("pass the path of a checkout of the application's VIP GitHub repository")
	}
	p.repo = repo
	content := wp.ContentDir(webroot)
	var conflicts []string
	for _, d := range vipRepoDirs {
		src := filepath.Join(repo, d)
		if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
			continue
		}
		p.links[d] = src
		dst := filepath.Join(content, d)
		fi, err := os.Lstat(dst)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return nil, err
		case fi.Mode()&os.ModeSymlink != 0:
			if canonicalPath(dst) != canonicalPath(src) {
				p.relink = append(p.relink, d)
			}
		case fi.IsDir():
			user, err := userEntries(dst, d)
			if err != nil {
				return nil, err
			}
			if len(user) > 0 {
				conflicts = append(conflicts, fmt.Sprintf("wp-content/%s (%s)", d, strings.Join(user, ", ")))
				continue
			}
			p.remove = append(p.remove, d)
		default:
			conflicts = append(conflicts, "wp-content/"+d+" (a file)")
		}
	}
	if len(p.links) == 0 {
		return nil, errs.New(errs.InvalidInput, "%s does not look like a VIP repository", repo).
			WithHint("expected one or more of: %s", strings.Join(vipRepoDirs, ", "))
	}
	if len(conflicts) > 0 {
		return nil, errs.New(errs.Conflict, "linking %s would replace files in %s", repo, strings.Join(conflicts, "; ")).
			WithHint("move that code into the VIP repository (or elsewhere) first, then retry; wpf only replaces empty or stock WordPress folders")
	}
	return p, nil
}

var stockThemeRe = regexp.MustCompile(`^twenty[a-z-]+$`)

// userEntries lists the entries of a wp-content subdirectory that are not stock WordPress files.
func userEntries(dir, kind string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		switch {
		case n == ".DS_Store", n == "index.php":
		case kind == "themes" && e.IsDir() && stockThemeRe.MatchString(n):
		case kind == "plugins" && (n == "akismet" || n == "hello.php"):
		default:
			out = append(out, n)
		}
	}
	return out, nil
}

// applyVIP turns a site directory into a VIP site (idempotent): VIP's mu-plugins at ref (or the
// pinned commit), the VIP block in wp-config.php, the multisite sunrise drop-in, and the
// application repository linked into wp-content. User files are moved aside, never deleted.
// It updates m (platform, pinned commit, repo) but does not write the manifest.
func (a *App) applyVIP(ctx context.Context, dir string, m *site.Manifest, plan *vipPlan, ref string) ([]string, error) {
	var warnings []string
	webroot := filepath.Join(dir, m.WebRoot)
	content := wp.ContentDir(webroot)
	if !fsutil.Exists(content) {
		return nil, errs.New(errs.NotFound, "%s has no wp-content directory", webroot)
	}
	if ref == "" && m.VIP != nil {
		ref = m.VIP.MUPlugins
	}
	cache, sha, err := a.Runtimes.VIPMUPlugins(ctx, ref)
	if err != nil {
		return nil, err
	}
	w, err := a.installVIPMUPlugins(webroot, cache, sha)
	warnings = append(warnings, w...)
	if err != nil {
		return warnings, err
	}

	// Application code from the VIP repository.
	for _, d := range plan.remove {
		if err := os.RemoveAll(filepath.Join(content, d)); err != nil {
			return warnings, err
		}
	}
	for _, d := range plan.relink {
		warnings = append(warnings, fmt.Sprintf("replaced the wp-content/%s symlink with a link to %s", d, plan.links[d]))
		if err := os.Remove(filepath.Join(content, d)); err != nil {
			return warnings, err
		}
	}
	for _, d := range vipRepoDirs {
		src, ok := plan.links[d]
		if !ok {
			continue
		}
		dst := filepath.Join(content, d)
		if _, err := os.Lstat(dst); err == nil {
			continue // already linked to the repository
		}
		target, err := filepath.Rel(canonicalPath(content), src)
		if err != nil {
			target = src
		}
		if err := os.Symlink(target, dst); err != nil {
			return warnings, errs.Wrap(err, errs.Internal, "link wp-content/%s", d)
		}
	}
	for _, d := range vipRequiredDirs {
		p := filepath.Join(content, d)
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(p, 0o755); err != nil {
				return warnings, err
			}
		}
	}

	if m.VIP == nil {
		m.VIP = &site.VIPSpec{}
	}
	m.Platform = site.PlatformVIP
	m.VIP.MUPlugins = sha
	if plan.repo != "" {
		if rel, err := filepath.Rel(canonicalPath(dir), plan.repo); err == nil {
			m.VIP.Repo = rel
		} else {
			m.VIP.Repo = plan.repo
		}
	}
	w, err = a.writeVIPConfig(dir, m)
	return append(warnings, w...), err
}

// installVIPMUPlugins makes wp-content/mu-plugins a clone of VIP's mu-plugins at sha, plus wpf's
// own mu-plugins. A mu-plugins directory wpf did not create is moved to mu-plugins.pre-vip.
func (a *App) installVIPMUPlugins(webroot, cache, sha string) ([]string, error) {
	var warnings []string
	mu := wp.MUPluginsDir(webroot)
	current := wp.VIPMUPluginsCommit(webroot)
	switch {
	case current == sha:
	case current != "":
		a.Logf("updating VIP mu-plugins %s → %s", short(current), short(sha))
		tmp := mu + ".wpf-new"
		_ = os.RemoveAll(tmp)
		if err := fsutil.CopyTree(cache, tmp); err != nil {
			_ = os.RemoveAll(tmp)
			return nil, errs.Wrap(err, errs.Internal, "copy VIP mu-plugins")
		}
		old := mu + ".wpf-old"
		_ = os.RemoveAll(old)
		if err := os.Rename(mu, old); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, mu); err != nil {
			_ = os.Rename(old, mu)
			return nil, err
		}
		_ = os.RemoveAll(old)
	default:
		if _, err := os.Lstat(mu); err == nil {
			if only, err := onlyWPFMUPlugins(mu); err != nil {
				return nil, err
			} else if only {
				if err := os.RemoveAll(mu); err != nil {
					return nil, err
				}
			} else {
				backup, err := moveAside(mu)
				if err != nil {
					return nil, errs.Wrap(err, errs.Internal, "move existing mu-plugins aside")
				}
				warnings = append(warnings, fmt.Sprintf("moved the existing mu-plugins to %s (VIP's platform mu-plugins replace them; put your own in client-mu-plugins)", backup))
			}
		}
		a.Logf("installing VIP mu-plugins %s", short(sha))
		if err := fsutil.CopyTree(cache, mu); err != nil {
			_ = os.RemoveAll(mu)
			return warnings, errs.Wrap(err, errs.Internal, "copy VIP mu-plugins")
		}
	}
	if err := wp.InstallMUPlugin(webroot); err != nil {
		return warnings, err
	}
	if err := wp.InstallVIPMUPlugin(webroot); err != nil {
		return warnings, err
	}
	return warnings, wp.WriteVIPMarker(webroot, sha)
}

// onlyWPFMUPlugins reports whether a mu-plugins directory holds nothing but wpf's own files.
func onlyWPFMUPlugins(dir string) (bool, error) {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return false, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		switch e.Name() {
		case "wpf.php", wp.VIPMUPluginFile, ".DS_Store":
		default:
			return false, nil
		}
	}
	return true, nil
}

// moveAside renames p to p.pre-vip (or p.pre-vip-<timestamp> if that exists) and returns the new path.
func moveAside(p string) (string, error) {
	dst := p + preVIPSuffix
	if _, err := os.Lstat(dst); err == nil {
		dst += "-" + time.Now().UTC().Format("20060102-150405")
	}
	return dst, os.Rename(p, dst)
}

// writeVIPConfig refreshes the VIP block in wp-config.php and the multisite sunrise drop-in.
func (a *App) writeVIPConfig(dir string, m *site.Manifest) ([]string, error) {
	var warnings []string
	webroot := filepath.Join(dir, m.WebRoot)
	cfg := wp.ConfigPath(webroot)
	if cfg == "" {
		return nil, errs.New(errs.NotFound, "no wp-config.php for %s", webroot)
	}
	multisite := m.Multisite != "" || wp.IsMultisiteConfig(cfg)
	if _, err := wp.SetVIPConfig(cfg, wp.VIPConfigOptions{WebRoot: canonicalPath(webroot), SiteDir: canonicalPath(dir)}); err != nil {
		return nil, errs.Wrap(err, errs.Internal, "update wp-config.php")
	}
	if multisite && !wp.IsWPFSunrise(webroot) {
		if p := wp.SunrisePath(webroot); fsutil.Exists(p) {
			backup, err := moveAside(p)
			if err != nil {
				return nil, err
			}
			warnings = append(warnings, fmt.Sprintf("moved the existing sunrise.php to %s; VIP's sunrise loads vip-config/client-sunrise.php instead", backup))
		}
		if err := wp.WriteSunrise(webroot); err != nil {
			return warnings, err
		}
	}
	return warnings, nil
}

// syncVIP runs before a VIP site starts: it installs the pinned mu-plugins if they are missing or
// were bumped in wpf.json (e.g. after a git pull), and refreshes wpf's generated VIP files.
func (a *App) syncVIP(ctx context.Context, s *site.Site) ([]string, error) {
	m := s.Manifest
	if !m.IsVIP() {
		return nil, nil
	}
	webroot := s.WebRoot()
	if m.VIP != nil && m.VIP.MUPlugins != "" && wp.VIPMUPluginsCommit(webroot) == m.VIP.MUPlugins {
		if err := wp.InstallVIPMUPlugin(webroot); err != nil {
			return nil, err
		}
		return a.writeVIPConfig(s.Path, m)
	}
	pinned := ""
	if m.VIP != nil {
		pinned = m.VIP.MUPlugins
	}
	// The repository is linked only on explicit request (create/set), never from wpf.json alone.
	w, err := a.applyVIP(ctx, s.Path, m, &vipPlan{webroot: webroot}, "")
	if err != nil {
		return w, err
	}
	if pinned != m.VIP.MUPlugins {
		if err := site.WriteManifest(s.Path, m); err != nil {
			return w, err
		}
	}
	return w, nil
}

// disableVIP turns a VIP site back into a regular site: the VIP block, sunrise drop-in, VIP
// mu-plugins and repository links are removed and whatever `--vip on` moved aside is restored.
func (a *App) disableVIP(ctx context.Context, s *site.Site) ([]string, error) {
	var warnings []string
	webroot := s.WebRoot()
	content := wp.ContentDir(webroot)
	if cfg := wp.ConfigPath(webroot); cfg != "" {
		if err := wp.RemoveVIPConfig(cfg); err != nil {
			return nil, errs.Wrap(err, errs.Internal, "update wp-config.php")
		}
		if b, err := os.ReadFile(cfg); err == nil && strings.Contains(string(b), "vip-config") {
			warnings = append(warnings, cfg+" still mentions vip-config outside wpf's block; remove that line if the site fails to load")
		}
	}
	if wp.IsWPFSunrise(webroot) {
		if err := os.Remove(wp.SunrisePath(webroot)); err != nil {
			return nil, err
		}
	}
	if err := restoreAside(wp.SunrisePath(webroot)); err != nil {
		warnings = append(warnings, "restore sunrise.php: "+err.Error())
	}

	mu := wp.MUPluginsDir(webroot)
	if wp.VIPMUPluginsCommit(webroot) != "" {
		if err := os.RemoveAll(mu); err != nil {
			return warnings, errs.Wrap(err, errs.Internal, "remove VIP mu-plugins")
		}
	} else {
		_ = os.Remove(filepath.Join(mu, wp.VIPMUPluginFile))
	}
	if err := restoreAside(mu); err != nil {
		warnings = append(warnings, "restore mu-plugins: "+err.Error())
	}
	if err := wp.InstallMUPlugin(webroot); err != nil {
		return warnings, err
	}

	// Unlink the repository: only symlinks into it are removed, never real directories.
	repo := ""
	if s.Manifest.VIP != nil && s.Manifest.VIP.Repo != "" {
		repo = s.Manifest.VIP.Repo
		if !filepath.IsAbs(repo) {
			repo = filepath.Join(s.Path, repo)
		}
		repo = canonicalPath(repo)
	}
	for _, d := range vipRepoDirs {
		p := filepath.Join(content, d)
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			if repo != "" && canonicalPath(p) == filepath.Join(repo, d) {
				if err := os.Remove(p); err != nil {
					return warnings, err
				}
			}
		case fi.IsDir():
			if empty, _ := fsutil.IsDirEmpty(p); empty && (d == "client-mu-plugins" || d == "vip-config") {
				_ = os.RemoveAll(p)
			}
		}
	}
	// A regular site needs themes and plugins; bring back the stock ones from WordPress core.
	var missing []string
	for _, d := range []string{"themes", "plugins"} {
		if _, err := os.Lstat(filepath.Join(content, d)); errors.Is(err, os.ErrNotExist) {
			missing = append(missing, d)
		}
	}
	if len(missing) > 0 {
		version := wp.Version(webroot)
		if version == "" {
			version = "latest"
		}
		core, _, err := a.Runtimes.WordPress(ctx, version)
		for _, d := range missing {
			if err == nil {
				err = fsutil.CopyTree(filepath.Join(core, "wp-content", d), filepath.Join(content, d))
			}
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("restore stock wp-content/%s: %v", d, err))
				_ = os.MkdirAll(filepath.Join(content, d), 0o755)
			}
		}
		if slices.Contains(missing, "themes") {
			warnings = append(warnings, "the VIP repository's themes are no longer linked; activate a theme with `wpf wp "+s.Name+" theme activate <theme>` if the site shows a blank page")
		}
	}
	s.Manifest.Platform = site.PlatformWordPress
	s.Manifest.VIP = nil
	return warnings, nil
}

// restoreAside moves p.pre-vip back to p when p does not exist.
func restoreAside(p string) error {
	backup := p + preVIPSuffix
	if _, err := os.Lstat(backup); err != nil {
		return nil //nolint:nilerr // nothing was moved aside
	}
	if _, err := os.Lstat(p); err == nil {
		return fmt.Errorf("%s exists; %s left in place", p, backup)
	}
	return os.Rename(backup, p)
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
