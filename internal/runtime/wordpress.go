package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
)

var wpVersionRe = regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`)

// WordPress returns the directory of an extracted WordPress core release ("latest" or x.y[.z]),
// downloading it if needed. The returned directory contains wp-load.php etc. and must be
// treated as read-only (copy it into a site).
func (m *Manager) WordPress(ctx context.Context, version string) (dir, resolved string, err error) {
	if version == "" || version == "latest" {
		version, err = m.latestWordPress(ctx)
		if err != nil {
			return "", "", err
		}
	}
	if !wpVersionRe.MatchString(version) {
		return "", "", errs.New(errs.InvalidInput, "invalid WordPress version %q", version)
	}
	final := filepath.Join(m.paths.WordPressCache(), version)
	if fsutil.Exists(final) {
		return final, version, nil
	}
	if m.Offline {
		return "", "", errs.New(errs.NotFound, "WordPress %s is not cached", version)
	}
	lock, err := fsutil.AcquireLock(ctx, filepath.Join(m.paths.Locks(), "wordpress-"+version+".lock"))
	if err != nil {
		return "", "", err
	}
	defer lock.Release()
	if fsutil.Exists(final) {
		return final, version, nil
	}
	url := fmt.Sprintf("https://downloads.wordpress.org/release/wordpress-%s.zip", version)
	archive, err := fetch(ctx, m.http, m.paths.Downloads(), url, m.logf)
	if err != nil {
		return "", "", err
	}
	tmp, err := os.MkdirTemp(m.paths.WordPressCache(), ".install-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmp) //nolint:errcheck
	if err := extract(archive, tmp, 1); err != nil {
		return "", "", fmt.Errorf("extract WordPress %s: %w", version, err)
	}
	if err := os.Rename(tmp, final); err != nil {
		return "", "", err
	}
	_ = os.Remove(archive)
	return final, version, nil
}

type latestCache struct {
	Version   string    `json:"version"`
	CheckedAt time.Time `json:"checked_at"`
}

// latestWordPress asks api.wordpress.org for the current release, caching the answer for an
// hour and falling back to the newest cached release when offline.
func (m *Manager) latestWordPress(ctx context.Context) (string, error) {
	cachePath := filepath.Join(m.paths.WordPressCache(), "latest.json")
	var c latestCache
	if err := fsutil.ReadJSON(cachePath, &c); err == nil && time.Since(c.CheckedAt) < time.Hour && c.Version != "" {
		return c.Version, nil
	}
	v, err := m.queryLatestWordPress(ctx)
	if err == nil {
		_ = fsutil.WriteJSON(cachePath, latestCache{Version: v, CheckedAt: time.Now()}, 0o644)
		return v, nil
	}
	if cached := m.newestCachedWordPress(); cached != "" {
		m.logf("could not check latest WordPress (%v); using cached %s", err, cached)
		return cached, nil
	}
	return "", errs.Wrap(err, errs.DownloadFailed, "find latest WordPress version")
}

func (m *Manager) queryLatestWordPress(ctx context.Context) (string, error) {
	if m.Offline {
		return "", errs.New(errs.Unavailable, "offline")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.wordpress.org/core/version-check/1.7/", nil)
	if err != nil {
		return "", err
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("version-check returned HTTP %d", resp.StatusCode)
	}
	var body struct {
		Offers []struct {
			Current string `json:"current"`
		} `json:"offers"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", err
	}
	if len(body.Offers) == 0 || !wpVersionRe.MatchString(body.Offers[0].Current) {
		return "", fmt.Errorf("unexpected version-check response")
	}
	return body.Offers[0].Current, nil
}

func (m *Manager) newestCachedWordPress() string {
	entries, _ := os.ReadDir(m.paths.WordPressCache())
	var vs []string
	for _, e := range entries {
		if e.IsDir() && wpVersionRe.MatchString(e.Name()) {
			vs = append(vs, e.Name())
		}
	}
	sort.Slice(vs, func(i, j int) bool { return compareVersions(vs[i], vs[j]) > 0 })
	if len(vs) == 0 {
		return ""
	}
	return vs[0]
}
