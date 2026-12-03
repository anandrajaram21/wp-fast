// Package runtime downloads, caches and locates the native binaries wpf runs:
// PHP (static builds), MySQL / MariaDB, Mailpit, WP-CLI and WordPress core.
//
// Nothing is containerized or emulated: every component is a native binary extracted
// under ~/.wpf/runtimes/<kind>/<version>/.
package runtime

import (
	"fmt"
	"regexp"
	goruntime "runtime"
	"sort"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

// Kind identifies a runtime component.
type Kind string

// Runtime kinds.
const (
	KindPHP     Kind = "php"
	KindMySQL   Kind = "mysql"
	KindMariaDB Kind = "mariadb"
	KindMailpit Kind = "mailpit"
	KindWPCLI   Kind = "wp-cli"
)

// Pinned versions. Minor versions resolve to these patch releases; exact versions are used as-is.
var (
	phpVersions = map[string]string{
		"8.1": "8.1.34",
		"8.2": "8.2.32",
		"8.3": "8.3.32",
		"8.4": "8.4.23",
		"8.5": "8.5.8",
	}
	mysqlVersions = map[string]string{
		"8.0": "8.0.46",
		"8.4": "8.4.13",
		"9.7": "9.7.1",
	}
	mariadbVersions = map[string]string{
		"10.11": "10.11.15",
		"11.4":  "11.4.10",
		"11.8":  "11.8.6",
	}
)

const (
	mailpitVersion = "1.34.1"
	wpcliVersion   = "3.0.1"
)

// Available lists the selectable versions for a kind (minor versions), newest first.
func Available(k Kind) []string {
	var m map[string]string
	switch k {
	case KindPHP:
		m = phpVersions
	case KindMySQL:
		m = mysqlVersions
	case KindMariaDB:
		m = mariadbVersions
	case KindMailpit:
		return []string{mailpitVersion}
	case KindWPCLI:
		return []string{wpcliVersion}
	case KindVIPMUPlugins:
		return []string{VIPMUPluginsDefaultRef}
	}
	out := make([]string, 0, len(m))
	for v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return compareVersions(out[i], out[j]) > 0 })
	return out
}

// resolveVersion maps "8.4" → "8.4.23"; full versions pass through.
func resolveVersion(k Kind, v string) (string, error) {
	var table map[string]string
	switch k {
	case KindPHP:
		table = phpVersions
	case KindMySQL:
		table = mysqlVersions
	case KindMariaDB:
		table = mariadbVersions
	case KindMailpit:
		return mailpitVersion, nil
	case KindWPCLI:
		return wpcliVersion, nil
	case KindVIPMUPlugins:
		if IsCommit(v) {
			return v, nil
		}
		return "", errs.New(errs.InvalidInput, "VIP mu-plugins versions are commit SHAs, got %q", v).WithHint("see `wpf runtime list`")
	}
	if full, ok := table[v]; ok {
		return full, nil
	}
	if exactVersionRe.MatchString(v) {
		return v, nil
	}
	return "", errs.New(errs.InvalidInput, "unsupported %s version %q", k, v).WithHint("available: %s (or an exact x.y.z release, or \"system\")", strings.Join(Available(k), ", "))
}

var exactVersionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// platform describes the host in the naming schemes used by upstream download sites.
type platform struct {
	os   string // darwin | linux
	arch string // arm64 | amd64
}

func host() platform { return platform{os: goruntime.GOOS, arch: goruntime.GOARCH} }

func (p platform) unameArch() (string, error) {
	switch p.arch {
	case "arm64":
		return "aarch64", nil
	case "amd64":
		return "x86_64", nil
	default:
		return "", unsupported(p)
	}
}

// source describes where to fetch a component and how to lay it out.
type source struct {
	url   string
	strip int    // leading path components to strip when extracting
	dest  string // optional subdirectory inside the install dir
}

func phpSources(p platform, version string) ([]source, error) {
	osName := map[string]string{"darwin": "macos", "linux": "linux"}[p.os]
	if osName == "" {
		return nil, unsupported(p)
	}
	arch, err := p.unameArch()
	if err != nil {
		return nil, err
	}
	base := "https://dl.static-php.dev/static-php-cli/bulk/php-" + version
	return []source{
		{url: fmt.Sprintf("%s-cli-%s-%s.tar.gz", base, osName, arch), dest: "bin"},
		{url: fmt.Sprintf("%s-fpm-%s-%s.tar.gz", base, osName, arch), dest: "bin"},
	}, nil
}

func mysqlSource(p platform, version string) (source, error) {
	dot := strings.LastIndex(version, ".")
	if dot <= 0 {
		return source{}, errs.New(errs.InvalidInput, "invalid mysql version %q", version)
	}
	series := version[:dot]
	var name string
	switch p.os {
	case "darwin":
		arch := map[string]string{"arm64": "arm64", "amd64": "x86_64"}[p.arch]
		if arch == "" {
			return source{}, unsupported(p)
		}
		name = fmt.Sprintf("mysql-%s-macos15-%s.tar.gz", version, arch)
	case "linux":
		arch, err := p.unameArch()
		if err != nil {
			return source{}, err
		}
		name = fmt.Sprintf("mysql-%s-linux-glibc2.28-%s.tar.xz", version, arch)
	default:
		return source{}, unsupported(p)
	}
	return source{url: fmt.Sprintf("https://dev.mysql.com/get/Downloads/MySQL-%s/%s", series, name), strip: 1}, nil
}

func mariadbSource(p platform, version string) (source, error) {
	if p.os != "linux" || p.arch != "amd64" {
		return source{}, errs.New(errs.Unsupported, "managed MariaDB builds are only published for linux/amd64").
			WithHint("install MariaDB (e.g. via nix or brew) and use --db mariadb:system, or use MySQL (--db mysql:8.4)")
	}
	name := fmt.Sprintf("mariadb-%s-linux-systemd-x86_64", version)
	return source{url: fmt.Sprintf("https://archive.mariadb.org/mariadb-%s/bintar-linux-systemd-x86_64/%s.tar.gz", version, name), strip: 1}, nil
}

func mailpitSource(p platform, version string) (source, error) {
	if p.os != "darwin" && p.os != "linux" {
		return source{}, unsupported(p)
	}
	return source{url: fmt.Sprintf("https://github.com/axllent/mailpit/releases/download/v%s/mailpit-%s-%s.tar.gz", version, p.os, p.arch)}, nil
}

func wpcliSource(version string) source {
	return source{url: fmt.Sprintf("https://github.com/wp-cli/wp-cli/releases/download/v%s/wp-cli-%s.phar", version, version)}
}

func unsupported(p platform) error {
	return errs.New(errs.Unsupported, "platform %s/%s is not supported", p.os, p.arch)
}

// compareVersions compares dotted numeric versions.
func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			_, _ = fmt.Sscanf(as[i], "%d", &x) // non-numeric parts compare as 0
		}
		if i < len(bs) {
			_, _ = fmt.Sscanf(bs[i], "%d", &y)
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}
