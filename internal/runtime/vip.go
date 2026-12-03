package runtime

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

// KindVIPMUPlugins is WordPress VIP's platform mu-plugins (Automattic/vip-go-mu-plugins-built),
// cached per commit under ~/.wpf/runtimes/vip-mu-plugins/<sha>/ and cloned into VIP sites.
const KindVIPMUPlugins Kind = "vip-mu-plugins"

const (
	vipMUPluginsRepo = "Automattic/vip-go-mu-plugins-built"
	// VIPMUPluginsDefaultRef is the branch new VIP sites pin (resolved to a commit).
	VIPMUPluginsDefaultRef = "master"
)

var (
	commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
	gitRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
)

// IsCommit reports whether s is a full 40-character commit SHA.
func IsCommit(s string) bool { return commitRe.MatchString(s) }

// VIPMUPlugins returns the cached tree of VIP's mu-plugins at ref (a branch, tag or commit;
// "" means master), downloading it if needed, and the commit it resolved to. The returned
// directory is shared and must be treated as read-only (clone it into a site).
func (m *Manager) VIPMUPlugins(ctx context.Context, ref string) (dir, sha string, err error) {
	sha, err = m.ResolveVIPMUPlugins(ctx, ref)
	if err != nil {
		return "", "", err
	}
	src := source{url: fmt.Sprintf("https://github.com/%s/archive/%s.tar.gz", vipMUPluginsRepo, sha), strip: 1}
	dir, err = m.ensure(ctx, KindVIPMUPlugins, sha, []source{src})
	if err != nil {
		return "", "", err
	}
	return dir, sha, nil
}

// ResolveVIPMUPlugins resolves a branch or tag of vip-go-mu-plugins-built to a commit SHA.
// Full commit SHAs are returned as-is without touching the network.
func (m *Manager) ResolveVIPMUPlugins(ctx context.Context, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || ref == "latest" {
		ref = VIPMUPluginsDefaultRef
	}
	if lower := strings.ToLower(ref); IsCommit(lower) {
		return lower, nil
	}
	if !gitRefRe.MatchString(ref) || strings.Contains(ref, "..") {
		return "", errs.New(errs.InvalidInput, "invalid VIP mu-plugins ref %q", ref).WithHint("use a branch (master), a tag, or a 40-character commit SHA")
	}
	if m.Offline {
		return "", errs.New(errs.Unavailable, "cannot resolve VIP mu-plugins %q offline", ref)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	url := fmt.Sprintf("https://github.com/%s.git/info/refs?service=git-upload-pack", vipMUPluginsRepo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return "", errs.Wrap(err, errs.DownloadFailed, "resolve VIP mu-plugins %s", ref).WithHint("check your internet connection, or pin a full commit SHA")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errs.New(errs.DownloadFailed, "resolve VIP mu-plugins %s: HTTP %d", ref, resp.StatusCode)
	}
	sha, err := findGitRef(io.LimitReader(resp.Body, 64<<20), ref)
	if err != nil {
		return "", errs.Wrap(err, errs.NotFound, "resolve VIP mu-plugins %s", ref).WithHint("use a branch or tag of github.com/%s, or a full commit SHA", vipMUPluginsRepo)
	}
	return sha, nil
}

// findGitRef scans a git smart-HTTP ref advertisement (pkt-line format) for a branch or tag
// named ref. Annotated tags resolve to the commit they point at.
func findGitRef(r io.Reader, ref string) (string, error) {
	want := map[string]int{
		"refs/heads/" + ref:        1,
		"refs/tags/" + ref:         2,
		"refs/tags/" + ref + "^{}": 3, // peeled annotated tag: the commit
	}
	if ref == "HEAD" || strings.HasPrefix(ref, "refs/") {
		want[ref] = 0
	}
	best, bestRank := "", -1
	br := bufio.NewReader(r)
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			break
		}
		n, err := strconv.ParseUint(string(hdr[:]), 16, 16)
		if err != nil {
			return "", fmt.Errorf("malformed ref advertisement")
		}
		if n < 4 { // flush / delimiter packet
			continue
		}
		line := make([]byte, n-4)
		if _, err := io.ReadFull(br, line); err != nil {
			return "", fmt.Errorf("truncated ref advertisement")
		}
		s := strings.TrimRight(string(line), "\n")
		if i := strings.IndexByte(s, 0); i >= 0 {
			s = s[:i]
		}
		sha, name, ok := strings.Cut(s, " ")
		if !ok || !IsCommit(sha) {
			continue
		}
		if rank, ok := want[name]; ok && rank > bestRank {
			best, bestRank = sha, rank
		}
	}
	if best == "" {
		return "", fmt.Errorf("ref %q not found", ref)
	}
	return best, nil
}
