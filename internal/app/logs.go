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

// Logs returns the last n lines of the given services' logs (all when services is empty).
func (a *App) Logs(query string, services []string, n int) (map[string]string, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	files := a.Layout(s).LogFiles()
	if len(services) == 0 {
		services = LogServices()
	}
	out := map[string]string{}
	for _, svc := range services {
		p, ok := files[svc]
		if !ok {
			return nil, errs.New(errs.InvalidInput, "unknown log %q", svc).WithHint("use one of: %s", strings.Join(LogServices(), ", "))
		}
		if _, err := os.Stat(p); err != nil {
			out[svc] = ""
			continue
		}
		out[svc] = supervisor.Tail(p, n)
	}
	return out, nil
}

// FollowLogs streams appended log lines to w until ctx is cancelled.
func (a *App) FollowLogs(ctx context.Context, query string, services []string, w io.Writer) error {
	s, err := a.Site(query)
	if err != nil {
		return err
	}
	files := a.Layout(s).LogFiles()
	if len(services) == 0 {
		services = LogServices()
	}
	sort.Strings(services)
	offsets := map[string]int64{}
	for _, svc := range services {
		if fi, err := os.Stat(files[svc]); err == nil {
			offsets[svc] = fi.Size()
		}
	}
	prefix := len(services) > 1
	for {
		for _, svc := range services {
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
			buf := make([]byte, fi.Size()-offsets[svc])
			n, _ := f.ReadAt(buf, offsets[svc])
			f.Close()
			offsets[svc] += int64(n)
			for _, line := range strings.SplitAfter(string(buf[:n]), "\n") {
				if line == "" {
					continue
				}
				if prefix {
					line = "[" + svc + "] " + line
				}
				_, _ = io.WriteString(w, line)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
	}
}
