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
	stopCh   chan struct{} // closed once when stopping becomes true
	ready    chan struct{} // open while starting; closed on ready/fail/stop
	readyErr error
	exited   chan struct{}
	restarts []time.Time
}

func (p *proc) markStopping() {
	if !p.stopping {
		p.stopping = true
		if p.stopCh != nil {
			close(p.stopCh)
		}
	}
}

func (p *proc) finishReady(err error) {
	if p.ready != nil {
		p.readyErr = err
		close(p.ready)
		p.ready = nil
	}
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

// Start launches the process and blocks until it is ready. Starting a running process is a no-op;
// concurrent callers for a starting process wait for the same startup attempt to finish.
func (s *Supervisor) Start(ctx context.Context, spec Spec) error {
	s.mu.Lock()
	if old, ok := s.procs[spec.Name]; ok {
		old.mu.Lock()
		st := old.state
		readyCh := old.ready
		if st != StateRunning && st != StateStarting {
			old.markStopping() // the replaced record must never relaunch
		}
		old.mu.Unlock()
		if st == StateRunning {
			s.mu.Unlock()
			return nil
		}
		if st == StateStarting && readyCh != nil {
			s.mu.Unlock()
			select {
			case <-readyCh:
				old.mu.Lock()
				err := old.readyErr
				old.mu.Unlock()
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	// Mark the new record as starting while still holding s.mu, so concurrent Start calls
	// for the same name wait on it instead of launching (and orphaning) a duplicate process.
	p := &proc{
		spec:   spec,
		state:  StateStarting,
		stopCh: make(chan struct{}),
		ready:  make(chan struct{}),
	}
	s.procs[spec.Name] = p
	s.mu.Unlock()

	if err := s.launch(p); err != nil {
		p.mu.Lock()
		if p.stopping {
			p.state = StateStopped
		} else {
			p.state = StateFailed
		}
		p.finishReady(err)
		p.mu.Unlock()
		return err
	}
	if err := waitReady(ctx, p); err != nil {
		p.mu.Lock()
		wasStopping := p.stopping
		p.mu.Unlock()
		_ = s.stopProc(context.Background(), p)
		var resErr error
		p.mu.Lock()
		if wasStopping {
			p.state = StateStopped
			resErr = errs.Wrap(err, errs.Cancelled, "%s stopped during startup", spec.Name)
		} else {
			p.state = StateFailed
			resErr = errs.Wrap(err, errs.ProcessFailed, "%s did not become ready", spec.Name).WithHint("log tail (%s):\n%s", spec.LogPath, Tail(spec.LogPath, 15))
		}
		p.finishReady(resErr)
		p.mu.Unlock()
		return resErr
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == StateStarting && !p.stopping {
		p.state = StateRunning
		p.finishReady(nil)
		return nil
	}
	err := errs.New(errs.Cancelled, "%s was stopped", spec.Name)
	p.finishReady(err)
	return err
}

func (s *Supervisor) launch(p *proc) error {
	spec := p.spec
	if err := os.MkdirAll(filepath.Dir(spec.LogPath), 0o755); err != nil {
		return err
	}
	if spec.PIDFile != "" {
		if err := os.MkdirAll(filepath.Dir(spec.PIDFile), 0o755); err != nil {
			return err
		}
	}
	logFile, err := os.OpenFile(spec.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(spec.Path, spec.Args...) //nolint:noctx // supervised process lifecycle is managed by Stop(), not Start() ctx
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
		_ = logFile.Close()
		return errs.New(errs.Cancelled, "%s was stopped", spec.Name)
	}
	if err := cmd.Start(); err != nil {
		p.mu.Unlock()
		_ = logFile.Close()
		return errs.Wrap(err, errs.ProcessFailed, "start %s", spec.Name)
	}
	// The child now holds its own descriptor for logFile; close the parent copy immediately.
	_ = logFile.Close()
	exited := make(chan struct{})
	p.cmd, p.state, p.exited = cmd, StateStarting, exited
	p.mu.Unlock()
	if spec.PIDFile != "" {
		_ = os.WriteFile(spec.PIDFile, []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o644)
	}

	go func() {
		err := cmd.Wait()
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
		p.finishReady(errs.New(errs.Cancelled, "%s was stopped", p.spec.Name))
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
	p.ready = make(chan struct{})
	stopCh := p.stopCh
	p.mu.Unlock()

	s.logf("%s exited unexpectedly (%v); restarting in %s", p.spec.Name, err, delay)
	timer := time.NewTimer(delay)
	select {
	case <-stopCh:
		timer.Stop()
	case <-timer.C:
	}

	p.mu.Lock()
	cancelled := p.stopping || p.cmd != cmd
	if p.stopping && p.cmd == cmd {
		p.state = StateStopped
		p.finishReady(errs.New(errs.Cancelled, "%s was stopped", p.spec.Name))
	}
	p.mu.Unlock()
	if cancelled {
		return
	}
	if err := s.launch(p); err != nil {
		p.mu.Lock()
		if errs.Is(err, errs.Cancelled) || p.stopping {
			p.state = StateStopped
		} else {
			s.logf("restart %s: %v", p.spec.Name, err)
			p.state = StateFailed
		}
		p.finishReady(err)
		p.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-stopCh:
			cancel()
		case <-stopWatch:
		}
	}()
	rerr := waitReady(ctx, p)
	close(stopWatch)
	if rerr != nil {
		s.logf("restart %s: not ready: %v", p.spec.Name, rerr)
		// stopProc always marks the record stopping, so decide stopped-vs-failed from
		// whether a stop had been requested before it.
		p.mu.Lock()
		wasStopping := p.stopping
		p.mu.Unlock()
		_ = s.stopProc(context.Background(), p)
		p.mu.Lock()
		if wasStopping {
			p.state = StateStopped
		} else {
			p.state = StateFailed
		}
		p.finishReady(rerr)
		p.mu.Unlock()
		return
	}
	p.mu.Lock()
	if p.state == StateStarting && !p.stopping {
		p.state = StateRunning
		p.finishReady(nil)
	} else {
		p.finishReady(errs.New(errs.Cancelled, "%s was stopped", p.spec.Name))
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

	// Abort any in-flight Ready probe immediately if the child exits.
	probeCtx, cancelProbe := context.WithCancel(ctx)
	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-exited:
			cancelProbe()
		case <-doneWatch:
		}
	}()
	defer func() {
		close(doneWatch)
		cancelProbe()
	}()

	delay := 10 * time.Millisecond
	for {
		err := p.spec.Ready(probeCtx)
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
	return s.stopProc(ctx, p)
}

func (s *Supervisor) stopProc(ctx context.Context, p *proc) error {
	p.mu.Lock()
	cmd, exited := p.cmd, p.exited
	p.markStopping()
	if cmd == nil || cmd.Process == nil {
		p.state = StateStopped
		p.finishReady(errs.New(errs.Cancelled, "%s was stopped", p.spec.Name))
		p.mu.Unlock()
		return nil
	}
	select {
	case <-exited:
		p.state = StateStopped
		p.finishReady(errs.New(errs.Cancelled, "%s was stopped", p.spec.Name))
		p.mu.Unlock()
		return nil
	default:
	}
	if p.state != StateStopped && p.state != StateFailed {
		p.state = StateStopping
	}
	p.mu.Unlock()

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
	if n <= 0 {
		return ""
	}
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
	readN, _ := f.ReadAt(buf, off)
	buf = buf[:readN]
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
	if !matchesLiveProcess(pid, exeBases) {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for range 100 {
		if syscall.Kill(pid, 0) != nil || !matchesLiveProcess(pid, exeBases) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Re-verify process identity immediately before SIGKILL to guard against PID reuse.
	if matchesLiveProcess(pid, exeBases) {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func matchesLiveProcess(pid int, exeBases []string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "stat=,comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	stat, comm, ok := parsePSStatComm(string(out))
	if !ok {
		return false
	}
	if strings.Contains(stat, "Z") {
		return false // zombie already exited; cannot be killed further
	}
	return contains(exeBases, filepath.Base(comm))
}

// parsePSStatComm splits `ps -o stat=,comm=` output. comm is everything after the state
// column: on macOS it is the full executable path, which may contain spaces.
func parsePSStatComm(out string) (stat, comm string, ok bool) {
	stat, comm, ok = strings.Cut(strings.TrimSpace(out), " ")
	comm = strings.TrimSpace(comm)
	return stat, comm, ok && stat != "" && comm != ""
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
