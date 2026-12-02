// Package supervisor runs and monitors long-lived child processes (php-fpm, mysqld, mailpit):
// start with readiness checks, restart with backoff on crash, graceful stop, and cleanup of
// processes orphaned by a previous daemon.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/output"
)

// Spec describes a process to supervise.
type Spec struct {
	Name         string   // unique key, e.g. "<site-id>/php"
	Path         string   // executable
	Args         []string // arguments (excluding argv[0])
	Env          []string // full environment; nil inherits the daemon's
	Dir          string
	LogPath      string // stdout+stderr are appended here
	PIDFile      string // written after start, removed after exit
	Ready        func(ctx context.Context) error
	ReadyTimeout time.Duration
	StopSignal   syscall.Signal
	StopTimeout  time.Duration
}

// State is a process's lifecycle state.
type State string

// States.
const (
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateStopping State = "stopping"
	StateStopped  State = "stopped"
	StateFailed   State = "failed"
)

type proc struct {
	spec     Spec
	mu       sync.Mutex
	cmd      *exec.Cmd
	state    State
	stopping bool
	exited   chan struct{}
	restarts []time.Time
}

// Supervisor owns a set of processes.
type Supervisor struct {
	mu    sync.Mutex
	procs map[string]*proc
	logf  output.Logf
}

// New creates a supervisor.
func New(logf output.Logf) *Supervisor {
	if logf == nil {
		logf = output.Discard
	}
	return &Supervisor{procs: map[string]*proc{}, logf: logf}
}

// Start launches the process and blocks until it is ready. Starting a running process is a no-op.
func (s *Supervisor) Start(ctx context.Context, spec Spec) error {
	s.mu.Lock()
	if old, ok := s.procs[spec.Name]; ok {
		old.mu.Lock()
		st := old.state
		if st != StateRunning && st != StateStarting {
			old.stopping = true // the replaced record must never relaunch
		}
		old.mu.Unlock()
		if st == StateRunning || st == StateStarting {
			s.mu.Unlock()
			return nil
		}
	}
	// Mark the new record as starting while still holding s.mu, so concurrent Start calls
	// for the same name see it and don't launch (and orphan) a duplicate process.
	p := &proc{spec: spec, state: StateStarting}
	s.procs[spec.Name] = p
	s.mu.Unlock()

	if err := s.launch(p); err != nil {
		p.mu.Lock()
		p.state = StateFailed
		p.mu.Unlock()
		return err
	}
	if err := waitReady(ctx, p); err != nil {
		_ = s.Stop(context.Background(), spec.Name)
		p.mu.Lock()
		p.state = StateFailed
		p.mu.Unlock()
		return errs.Wrap(err, errs.ProcessFailed, "%s did not become ready", spec.Name).WithHint("log tail (%s):\n%s", spec.LogPath, Tail(spec.LogPath, 15))
	}
	p.mu.Lock()
	if p.state == StateStarting {
		p.state = StateRunning
	}
	p.mu.Unlock()
	return nil
}

func (s *Supervisor) launch(p *proc) error {
	spec := p.spec
	if err := os.MkdirAll(filepath.Dir(spec.LogPath), 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(spec.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Env = spec.Env
	cmd.Dir = spec.Dir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Start under the lock so a concurrent Stop either prevents the launch or sees the new
	// process; a stop requested during a crash-restart backoff is never lost.
	p.mu.Lock()
	if p.stopping {
		p.mu.Unlock()
		logFile.Close()
		return errs.New(errs.Cancelled, "%s was stopped", spec.Name)
	}
	if err := cmd.Start(); err != nil {
		p.mu.Unlock()
		logFile.Close()
		return errs.Wrap(err, errs.ProcessFailed, "start %s", spec.Name)
	}
	exited := make(chan struct{})
	p.cmd, p.state, p.exited = cmd, StateStarting, exited
	p.mu.Unlock()
	if spec.PIDFile != "" {
		_ = os.WriteFile(spec.PIDFile, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o644)
	}

	go func() {
		err := cmd.Wait()
		logFile.Close()
		if spec.PIDFile != "" {
			_ = os.Remove(spec.PIDFile)
		}
		// Record a requested stop before signalling exit, so Stop's caller observes StateStopped.
		p.mu.Lock()
		if p.cmd == cmd && p.stopping {
			p.state = StateStopped
		}
		p.mu.Unlock()
		close(exited)
		s.onExit(p, cmd, err)
	}()
	return nil
}

// onExit restarts crashed processes with exponential backoff (max 5 restarts per minute).
func (s *Supervisor) onExit(p *proc, cmd *exec.Cmd, err error) {
	p.mu.Lock()
	if p.cmd != cmd { // superseded
		p.mu.Unlock()
		return
	}
	if p.stopping {
		p.state = StateStopped
		p.mu.Unlock()
		return
	}
	wasStarting := p.state == StateStarting
	now := time.Now()
	recent := p.restarts[:0]
	for _, t := range p.restarts {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	p.restarts = recent
	if wasStarting || len(recent) >= 5 {
		p.state = StateFailed
		p.mu.Unlock()
		s.logf("%s exited (%v); not restarting", p.spec.Name, err)
		return
	}
	p.restarts = append(p.restarts, now)
	delay := time.Duration(1<<len(recent)) * time.Second
	p.state = StateStarting
	p.mu.Unlock()

	s.logf("%s exited unexpectedly (%v); restarting in %s", p.spec.Name, err, delay)
	time.Sleep(delay)
	p.mu.Lock()
	cancelled := p.stopping || p.cmd != cmd
	if p.stopping && p.cmd == cmd {
		p.state = StateStopped
	}
	p.mu.Unlock()
	if cancelled {
		return
	}
	if err := s.launch(p); err != nil {
		p.mu.Lock()
		if errs.Is(err, errs.Cancelled) {
			p.state = StateStopped
		} else {
			s.logf("restart %s: %v", p.spec.Name, err)
			p.state = StateFailed
		}
		p.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), readyTimeout(p.spec))
	defer cancel()
	if err := waitReady(ctx, p); err != nil {
		s.logf("restart %s: not ready: %v", p.spec.Name, err)
		return
	}
	p.mu.Lock()
	if p.state == StateStarting {
		p.state = StateRunning
	}
	p.mu.Unlock()
}

func readyTimeout(spec Spec) time.Duration {
	if spec.ReadyTimeout > 0 {
		return spec.ReadyTimeout
	}
	return 30 * time.Second
}

func waitReady(ctx context.Context, p *proc) error {
	if p.spec.Ready == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, readyTimeout(p.spec))
	defer cancel()
	p.mu.Lock()
	exited := p.exited
	p.mu.Unlock()
	delay := 10 * time.Millisecond
	for {
		err := p.spec.Ready(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-exited:
			return errors.New("process exited during startup")
		case <-ctx.Done():
			return fmt.Errorf("timed out: %w", err)
		case <-time.After(delay):
		}
		if delay < 200*time.Millisecond {
			delay *= 2
		}
	}
}

// Stop gracefully stops a process (SIGTERM, then SIGKILL after StopTimeout).
func (s *Supervisor) Stop(ctx context.Context, name string) error {
	s.mu.Lock()
	p, ok := s.procs[name]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	p.mu.Lock()
	cmd, exited := p.cmd, p.exited
	p.stopping = true
	if p.state != StateStopped && p.state != StateFailed {
		p.state = StateStopping
	}
	p.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	select {
	case <-exited:
		return nil
	default:
	}
	sig := p.spec.StopSignal
	if sig == 0 {
		sig = syscall.SIGTERM
	}
	_ = cmd.Process.Signal(sig)
	timeout := p.spec.StopTimeout
	if timeout == 0 {
		timeout = 20 * time.Second
	}
	select {
	case <-exited:
	case <-time.After(timeout):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-exited
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-exited
	}
	return nil
}

// StopPrefix stops every process whose name starts with prefix, in parallel.
func (s *Supervisor) StopPrefix(ctx context.Context, prefix string) {
	var wg sync.WaitGroup
	for _, name := range s.Names() {
		if strings.HasPrefix(name, prefix) {
			wg.Add(1)
			go func(n string) {
				defer wg.Done()
				_ = s.Stop(ctx, n)
			}(name)
		}
	}
	wg.Wait()
}

// Names lists all known process names.
func (s *Supervisor) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.procs))
	for n := range s.procs {
		out = append(out, n)
	}
	return out
}

// Status returns a process's state and pid.
func (s *Supervisor) Status(name string) (State, int) {
	s.mu.Lock()
	p, ok := s.procs[name]
	s.mu.Unlock()
	if !ok {
		return StateStopped, 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pid := 0
	if p.cmd != nil && p.cmd.Process != nil && (p.state == StateRunning || p.state == StateStarting) {
		pid = p.cmd.Process.Pid
	}
	return p.state, pid
}

// Tail returns the last n lines of a file (best effort).
func Tail(path string, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return "(no log)"
	}
	defer f.Close()
	const max = 64 << 10
	fi, err := f.Stat()
	if err != nil {
		return "(no log)"
	}
	off := fi.Size() - max
	if off < 0 {
		off = 0
	}
	buf := make([]byte, fi.Size()-off)
	_, _ = f.ReadAt(buf, off)
	lines := strings.Split(strings.TrimRight(string(buf), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// KillStale terminates a process left behind by a previous daemon, identified by a pid file.
// The process is only signalled if its executable name is one of exeBases, guarding against
// pid reuse.
func KillStale(pidFile string, exeBases ...string) {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	defer os.Remove(pidFile)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 {
		return
	}
	if syscall.Kill(pid, 0) != nil {
		return
	}
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil || !contains(exeBases, filepath.Base(strings.TrimSpace(string(out)))) {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for i := 0; i < 100; i++ {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
