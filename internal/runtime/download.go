package runtime

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/output"
)

// fetch downloads rawURL into dir (if not already cached) and returns the local file path.
func fetch(ctx context.Context, client *http.Client, dir, rawURL string, logf output.Logf) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" {
		return "", errs.New(errs.DownloadFailed, "invalid download URL %q", rawURL)
	}
	name := path.Base(u.Path)
	if name == "" || name == "." || name == "/" {
		return "", errs.New(errs.DownloadFailed, "download URL %q has no filename", rawURL)
	}
	dest := filepath.Join(dir, name)
	if fi, err := os.Stat(dest); err == nil && fi.Size() > 0 {
		return dest, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	// Keep Go's default User-Agent: some mirrors (dev.mysql.com) reject custom ones.
	resp, err := client.Do(req)
	if err != nil {
		return "", errs.Wrap(err, errs.DownloadFailed, "download %s", rawURL).WithHint("check your internet connection and retry")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errs.New(errs.DownloadFailed, "download %s: HTTP %d", rawURL, resp.StatusCode)
	}
	tmp, err := os.CreateTemp(dir, ".dl-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // no-op after rename

	pr := &progressReader{r: resp.Body, total: resp.ContentLength, name: name, logf: logf, last: time.Now()}
	logf("downloading %s%s", pr.name, sizeSuffix(resp.ContentLength))
	n, err := io.Copy(tmp, pr)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", errs.Wrap(err, errs.DownloadFailed, "download %s", rawURL)
	}
	if resp.ContentLength > 0 && n != resp.ContentLength {
		return "", errs.New(errs.DownloadFailed, "download %s: got %d of %d bytes", rawURL, n, resp.ContentLength)
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return "", err
	}
	return dest, nil
}

func sizeSuffix(n int64) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf(" (%.1f MB)", float64(n)/1e6)
}

// progressReader reports download progress at most every few seconds.
type progressReader struct {
	r     io.Reader
	total int64
	done  int64
	name  string
	logf  output.Logf
	last  time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if p.total > 0 && time.Since(p.last) > 3*time.Second {
		p.last = time.Now()
		p.logf("  %s: %d%%", p.name, p.done*100/p.total)
	}
	return n, err
}
