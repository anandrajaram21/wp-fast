package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/output"
	"github.com/anandrajaram21/wp-fast/internal/paths"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

// Manager installs and locates runtimes.
type Manager struct {
	paths paths.Paths
	http  *http.Client
	logf  output.Logf
	// Offline forbids downloads; missing runtimes produce errors instead. The daemon runs offline
	// so it never blocks on the network — the CLI installs runtimes before asking it to start a site.
	Offline bool
}

// NewManager returns a runtime manager.
func NewManager(p paths.Paths, logf output.Logf) *Manager {
	if logf == nil {
		logf = output.Discard
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 30 * time.Second
	hc := &http.Client{
		Timeout:   30 * time.Minute,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if req.URL.Scheme != "https" {
				return fmt.Errorf("refusing non-HTTPS redirect to %s", req.URL)
			}
			return nil
		},
	}
	return &Manager{paths: p, http: hc, logf: logf}
}

// PHP is an installed PHP runtime.
type PHP struct {
	Version string `json:"version"`
	CLI     string `json:"cli"`
	FPM     string `json:"fpm"`
	System  bool   `json:"system,omitempty"`
}

// Database is an installed database server distribution.
type Database struct {
	Engine    string `json:"engine"`
	Version   string `json:"version"`
	BaseDir   string `json:"basedir"`
	Server    string `json:"server"`
	Client    string `json:"client"`
	Dump      string `json:"dump"`
	InstallDB string `json:"install_db,omitempty"` // MariaDB only
	System    bool   `json:"system,omitempty"`
}

// Installed describes an installed managed runtime.
type Installed struct {
	Kind    Kind   `json:"kind"`
	Version string `json:"version"`
	Path    string `json:"path"`
}

func (m *Manager) dir(k Kind, version string) string {
	return filepath.Join(m.paths.Runtimes(), string(k), version)
}

// ensure installs sources into the runtime dir for (k, version) unless already present.
func (m *Manager) ensure(ctx context.Context, k Kind, version string, srcs []source) (string, error) {
	final := m.dir(k, version)
	if fsutil.Exists(final) {
		return final, nil
	}
	if m.Offline {
		return "", errs.New(errs.NotFound, "%s %s is not installed", k, version).WithHint("run `wpf runtime install %s %s`", k, version)
	}
	lock, err := fsutil.AcquireLock(ctx, filepath.Join(m.paths.Locks(), fmt.Sprintf("runtime-%s-%s.lock", k, version)))
	if err != nil {
		return "", err
	}
	defer lock.Release()
	if fsutil.Exists(final) { // installed by a concurrent process while we waited
		return final, nil
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(final), ".install-"+version+"-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp) //nolint:errcheck // cleanup on failure; no-op after rename
	installing := false
	for _, s := range srcs {
		archive, err := fetch(ctx, m.http, m.paths.Downloads(), s.url, m.logf)
		if err != nil {
			return "", err
		}
		dest := tmp
		if s.dest != "" {
			dest = filepath.Join(tmp, s.dest)
		}
		if strings.HasSuffix(archive, ".phar") {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return "", err
			}
			if err := fsutil.CopyFile(archive, filepath.Join(dest, "wp-cli.phar"), 0o644); err != nil {
				return "", err
			}
			continue
		}
		if !installing {
			m.logf("installing %s %s", k, version)
			installing = true
		}
		if err := extract(archive, dest, s.strip); err != nil {
			return "", fmt.Errorf("extract %s: %w", filepath.Base(archive), err)
		}
		_ = os.Remove(archive) // archives are large; the extracted tree is the cache
	}
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	return final, nil
}

// PHP returns the PHP runtime for a version ("8.4", "8.4.23" or "system"), installing it if needed.
func (m *Manager) PHP(ctx context.Context, version string) (*PHP, error) {
	if version == site.SystemVersion {
		return systemPHP(ctx)
	}
	full, err := resolveVersion(KindPHP, version)
	if err != nil {
		return nil, err
	}
	srcs, err := phpSources(host(), full)
	if err != nil {
		return nil, err
	}
	dir, err := m.ensure(ctx, KindPHP, full, srcs)
	if err != nil {
		return nil, err
	}
	return &PHP{Version: full, CLI: filepath.Join(dir, "bin", "php"), FPM: filepath.Join(dir, "bin", "php-fpm")}, nil
}

// Database returns the database distribution for a spec, installing it if needed.
func (m *Manager) Database(ctx context.Context, spec site.DatabaseSpec) (*Database, error) {
	if spec.Version == site.SystemVersion {
		return systemDatabase(ctx, spec.Engine)
	}
	kind := Kind(spec.Engine)
	full, err := resolveVersion(kind, spec.Version)
	if err != nil {
		return nil, err
	}
	var src source
	switch kind {
	case KindMySQL:
		src, err = mysqlSource(host(), full)
	case KindMariaDB:
		src, err = mariadbSource(host(), full)
	default:
		return nil, errs.New(errs.InvalidInput, "unknown database engine %q", spec.Engine)
	}
	if err != nil {
		return nil, err
	}
	dir, err := m.ensure(ctx, kind, full, []source{src})
	if err != nil {
		return nil, err
	}
	return databaseAt(spec.Engine, full, dir, false), nil
}

func databaseAt(engine, version, base string, system bool) *Database {
	bin := func(name string) string { return filepath.Join(base, "bin", name) }
	d := &Database{Engine: engine, Version: version, BaseDir: base, System: system}
	if engine == site.EngineMariaDB {
		d.Server, d.Client, d.Dump = bin("mariadbd"), bin("mariadb"), bin("mariadb-dump")
		d.InstallDB = filepath.Join(base, "scripts", "mariadb-install-db")
		if !fsutil.Exists(d.InstallDB) {
			d.InstallDB = bin("mariadb-install-db")
		}
		return d
	}
	d.Server, d.Client, d.Dump = bin("mysqld"), bin("mysql"), bin("mysqldump")
	return d
}

// Mailpit returns the mailpit binary path, installing it if needed.
func (m *Manager) Mailpit(ctx context.Context) (string, error) {
	src, err := mailpitSource(host(), mailpitVersion)
	if err != nil {
		return "", err
	}
	dir, err := m.ensure(ctx, KindMailpit, mailpitVersion, []source{src})
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mailpit"), nil
}

// WPCLI returns the wp-cli.phar path, installing it if needed.
func (m *Manager) WPCLI(ctx context.Context) (string, error) {
	dir, err := m.ensure(ctx, KindWPCLI, wpcliVersion, []source{wpcliSource(wpcliVersion)})
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wp-cli.phar"), nil
}

// List returns installed managed runtimes.
func (m *Manager) List() ([]Installed, error) {
	var out []Installed
	for _, k := range []Kind{KindPHP, KindMySQL, KindMariaDB, KindMailpit, KindWPCLI, KindVIPMUPlugins} {
		entries, err := os.ReadDir(filepath.Join(m.paths.Runtimes(), string(k)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				out = append(out, Installed{Kind: k, Version: e.Name(), Path: filepath.Join(m.paths.Runtimes(), string(k), e.Name())})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return compareVersions(out[i].Version, out[j].Version) > 0
	})
	return out, nil
}

// Remove deletes an installed runtime under the per-version lock.
func (m *Manager) Remove(ctx context.Context, k Kind, version string) error {
	full, err := resolveVersion(k, version)
	if err != nil {
		return err
	}
	lock, err := fsutil.AcquireLock(ctx, filepath.Join(m.paths.Locks(), fmt.Sprintf("runtime-%s-%s.lock", k, full)))
	if err != nil {
		return err
	}
	defer lock.Release()
	dir := m.dir(k, full)
	if !fsutil.Exists(dir) {
		return errs.New(errs.NotFound, "%s %s is not installed", k, full)
	}
	return os.RemoveAll(dir)
}

// ResolveVersion exposes version resolution ("8.4" → "8.4.23") for display and validation.
func ResolveVersion(k Kind, v string) (string, error) {
	if v == site.SystemVersion {
		return v, nil
	}
	return resolveVersion(k, v)
}

func systemPHP(ctx context.Context) (*PHP, error) {
	cli, err := exec.LookPath("php")
	if err != nil {
		return nil, errs.New(errs.NotFound, "php not found on PATH").WithHint("install PHP or use a managed version, e.g. --php 8.4")
	}
	fpm, err := exec.LookPath("php-fpm")
	if err != nil {
		candidate := filepath.Join(filepath.Dir(filepath.Dir(cli)), "sbin", "php-fpm")
		if !fsutil.Exists(candidate) {
			return nil, errs.New(errs.NotFound, "php-fpm not found on PATH").WithHint("install php-fpm or use a managed version, e.g. --php 8.4")
		}
		fpm = candidate
	}
	out, err := exec.CommandContext(ctx, cli, "-r", "echo PHP_VERSION;").Output()
	if err != nil {
		return nil, errs.Wrap(err, errs.ProcessFailed, "run %s", cli)
	}
	return &PHP{Version: strings.TrimSpace(string(out)), CLI: cli, FPM: fpm, System: true}, nil
}

func systemDatabase(ctx context.Context, engine string) (*Database, error) {
	candidates := []string{"mysqld"}
	if engine == site.EngineMariaDB {
		candidates = []string{"mariadbd", "mysqld"}
	}
	for _, c := range candidates {
		p, err := exec.LookPath(c)
		if err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			real = p
		}
		out, err := exec.CommandContext(ctx, real, "--version").Output()
		if err != nil {
			continue
		}
		ver := string(out)
		isMaria := strings.Contains(strings.ToLower(ver), "mariadb")
		if (engine == site.EngineMariaDB) != isMaria {
			continue
		}
		d := databaseAt(engine, parseServerVersion(ver), filepath.Dir(filepath.Dir(real)), true)
		d.Server = real
		return d, nil
	}
	return nil, errs.New(errs.NotFound, "%s server not found on PATH", engine).WithHint("install %s or use a managed version, e.g. --db mysql:8.4", engine)
}

// parseServerVersion extracts "8.4.3" or "11.4.2" from `mysqld --version` output.
func parseServerVersion(s string) string {
	for _, f := range strings.Fields(s) {
		v := strings.SplitN(strings.TrimPrefix(f, "v"), "-", 2)[0]
		if strings.Count(v, ".") == 2 && v[0] >= '0' && v[0] <= '9' {
			return v
		}
	}
	return "unknown"
}
