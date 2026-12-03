package app

import (
	"context"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/supervisor"
)

// LogServices lists the valid --service values.
func LogServices() []string { return []string{"php", "fpm", "mysql", "access", "web"} }

func validateLogServices(files map[string]string, services []string) ([]string, error) {
	if len(services) == 0 {
		return LogServices(), nil
	}
	seen := make(map[string]bool, len(services))
	out := make([]string, 0, len(services))
	for _, svc := range services {
		if _, ok := files[svc]; !ok {
			return nil, errs.New(errs.InvalidInput, "unknown log %q", svc).WithHint("use one of: %s", strings.Join(LogServices(), ", "))
		}
		if !seen[svc] {
			seen[svc] = true
			out = append(out, svc)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Logs returns the last n lines of the given services' logs (all when services is empty).
func (a *App) Logs(query string, services []string, n int) (map[string]string, error) {
	if n < 0 {
		return nil, errs.New(errs.InvalidInput, "line count must be >= 0, got %d", n)
	}
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	files := a.Layout(s).LogFiles()
	svcs, err := validateLogServices(files, services)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(svcs))
	for _, svc := range svcs {
		p := files[svc]
		if _, err := os.Stat(p); err != nil {
			out[svc] = ""
			continue
		}
		out[svc] = supervisor.Tail(p, n)
	}
	return out, nil
}

// FollowLogs streams appended log lines to w until ctx is cancelled or w returns an error.
func (a *App) FollowLogs(ctx context.Context, query string, services []string, w io.Writer) error {
	s, err := a.Site(query)
	if err != nil {
		return err
	}
	files := a.Layout(s).LogFiles()
	svcs, err := validateLogServices(files, services)
	if err != nil {
		return err
	}
	offsets := map[string]int64{}
	for _, svc := range svcs {
		if fi, err := os.Stat(files[svc]); err == nil {
			offsets[svc] = fi.Size()
		}
	}
	prefix := len(svcs) > 1
	buf := make([]byte, 64*1024)
	for {
		for _, svc := range svcs {
			p := files[svc]
			fi, err := os.Stat(p)
			if err != nil {
				continue
			}
			if fi.Size() < offsets[svc] {
				offsets[svc] = 0 // truncated/rotated
			}
			if fi.Size() == offsets[svc] {
				continue
			}
			f, err := os.Open(p)
			if err != nil {
				continue
			}
			for offsets[svc] < fi.Size() {
				n, rerr := f.ReadAt(buf, offsets[svc])
				if n > 0 {
					offsets[svc] += int64(n)
					for _, line := range strings.SplitAfter(string(buf[:n]), "\n") {
						if line == "" {
							continue
						}
						if prefix {
							line = "[" + svc + "] " + line
						}
						if _, werr := io.WriteString(w, line); werr != nil {
							_ = f.Close()
							return nil //nolint:nilerr // stop following cleanly when downstream closes (broken pipe)
						}
					}
				}
				if rerr != nil || n == 0 {
					break
				}
			}
			_ = f.Close()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
	}
}
