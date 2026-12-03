package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/output"
	"github.com/anandrajaram21/wp-fast/internal/paths"
)

const maxAPIResponseBytes = 10 << 20 // 10 MiB

// Client talks to the daemon over its unix socket.
type Client struct {
	paths paths.Paths
	hc    *http.Client
}

// NewClient returns a daemon client.
func NewClient(p paths.Paths) *Client {
	sock := p.DaemonSocket()
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 5 * time.Second}
			return d.DialContext(ctx, "unix", sock)
		},
		DisableKeepAlives: true,
	}
	return &Client{paths: p, hc: &http.Client{Transport: tr}}
}

func (c *Client) call(ctx context.Context, method, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "http://wpfd"+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return errs.Wrap(err, errs.Cancelled, "daemon request cancelled")
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errs.Wrap(err, errs.Unavailable, "wpf daemon request timed out").WithHint("see `wpf daemon status` or %s", c.paths.DaemonLog())
		}
		return errs.Wrap(err, errs.Unavailable, "wpf daemon is not running").WithHint("it starts automatically with `wpf start`; see `wpf daemon status`")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxAPIResponseBytes {
		return errs.New(errs.Internal, "daemon response exceeded %d bytes", maxAPIResponseBytes)
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error *errs.Error `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil && e.Error != nil {
			return e.Error
		}
		return errs.New(errs.Internal, "daemon returned HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(body))
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

// Status returns daemon status, or an Unavailable error if it is not running.
func (c *Client) Status(ctx context.Context) (*Status, error) {
	var st Status
	if err := c.call(ctx, http.MethodGet, "/v1/status", &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// StartSite starts a site and waits until it is ready.
func (c *Client) StartSite(ctx context.Context, id string) (*SiteStatus, error) {
	var st SiteStatus
	if err := c.call(ctx, http.MethodPost, "/v1/sites/"+url.PathEscape(id)+"/start", &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// StopSite stops a site.
func (c *Client) StopSite(ctx context.Context, id string) (*SiteStatus, error) {
	var st SiteStatus
	if err := c.call(ctx, http.MethodPost, "/v1/sites/"+url.PathEscape(id)+"/stop", &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// RestartSite restarts a site.
func (c *Client) RestartSite(ctx context.Context, id string) (*SiteStatus, error) {
	var st SiteStatus
	if err := c.call(ctx, http.MethodPost, "/v1/sites/"+url.PathEscape(id)+"/restart", &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// Reload makes the daemon re-read the site registry (after create/delete/rename).
func (c *Client) Reload(ctx context.Context) error {
	return c.call(ctx, http.MethodPost, "/v1/reload", nil)
}

// Shutdown stops the daemon and every site. With keepState, running sites are restored the
// next time the daemon starts.
func (c *Client) Shutdown(ctx context.Context, keepState bool) error {
	st, err := c.Status(ctx)
	if err != nil {
		return err
	}
	q := ""
	if keepState {
		q = "?keep_state=1"
	}
	if err := c.call(ctx, http.MethodPost, "/v1/shutdown"+q, nil); err != nil {
		return err
	}
	if st.PID <= 0 {
		return nil
	}
	// The control socket disappears as soon as the API stops, before sites are stopped, so
	// wait for the process itself to exit.
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(st.PID, 0); errors.Is(err, syscall.ESRCH) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return errs.New(errs.Internal, "daemon (pid %d) did not stop within 60s", st.PID)
}

// Ensure makes sure a daemon from this exact binary is running, starting (or upgrading) it
// as needed. Sites running under an outdated daemon are restored by the new one.
func (c *Client) Ensure(ctx context.Context, logf output.Logf) (*Status, error) {
	exe, mod := identity(daemonExe())
	if st, err := c.Status(ctx); err == nil && st.Exe == exe && st.ExeModTime == mod {
		return st, nil
	}
	if err := c.paths.Ensure(); err != nil {
		return nil, err
	}
	// Serialize concurrent Ensure/spawn calls so parallel CLI/MCP commands do not race
	// on starting duplicate daemons or clobbering wpfd.error.
	lock, err := fsutil.AcquireLock(ctx, filepath.Join(c.paths.Locks(), "daemon-spawn.lock"))
	if err != nil {
		return nil, err
	}
	defer lock.Release()

	if st, err := c.Status(ctx); err == nil {
		if st.Exe == exe && st.ExeModTime == mod {
			return st, nil
		}
		logf("restarting wpf daemon (binary changed)")
		if err := c.Shutdown(ctx, true); err != nil {
			return nil, err
		}
	}
	if err := c.spawn(ctx); err != nil {
		return nil, err
	}
	return c.Status(ctx)
}

// daemonExe is the binary to run as the daemon: $WPF_EXE (used by tests) or this executable.
func daemonExe() string {
	if p := os.Getenv("WPF_EXE"); p != "" {
		return p
	}
	exe, _ := os.Executable()
	return exe
}

func (c *Client) spawn(ctx context.Context) error {
	exe := daemonExe()
	if err := c.paths.Ensure(); err != nil {
		return err
	}
	_ = os.Remove(startupErrorPath(c.paths))
	logFile, err := os.OpenFile(c.paths.DaemonLog(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer devnull.Close()
	cmd := exec.Command(exe, "daemon", "run") //nolint:noctx // detached background daemon must outlive caller context
	cmd.Env = append(os.Environ(), "WPF_HOME="+c.paths.Home)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return errs.Wrap(err, errs.ProcessFailed, "start wpf daemon")
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()

	deadline := time.After(20 * time.Second)
	for {
		if _, err := c.Status(ctx); err == nil {
			return nil // the daemon is detached (setsid) and outlives this process
		}
		select {
		case <-exited:
			var e errs.Error
			if b, err := os.ReadFile(startupErrorPath(c.paths)); err == nil && json.Unmarshal(b, &e) == nil && e.Message != "" {
				return &e
			}
			return errs.New(errs.ProcessFailed, "wpf daemon exited during startup").WithHint("see %s", c.paths.DaemonLog())
		case <-deadline:
			return errs.New(errs.ProcessFailed, "wpf daemon did not start within 20s").WithHint("see %s", c.paths.DaemonLog())
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// String renders a site status briefly.
func (s SiteStatus) String() string {
	if s.Error != "" {
		return fmt.Sprintf("%s (%s)", s.State, s.Error)
	}
	return s.State
}
