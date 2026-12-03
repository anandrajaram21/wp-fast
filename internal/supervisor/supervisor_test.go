package supervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

func TestStartStop(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ready")
	s := New(nil)
	spec := Spec{
		Name:    "t/sleep",
		Path:    "/bin/sh",
		Args:    []string{"-c", "touch " + marker + "; exec sleep 30"},
		LogPath: filepath.Join(dir, "log"),
		PIDFile: filepath.Join(dir, "pid"),
		Ready: func(context.Context) error {
			if _, err := os.Stat(marker); err != nil {
				return err
			}
			return nil
		},
	}
	if err := s.Start(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if st, pid := s.Status("t/sleep"); st != StateRunning || pid == 0 {
		t.Fatalf("status = %s %d", st, pid)
	}
	if err := s.Start(context.Background(), spec); err != nil {
		t.Fatalf("second start should be a no-op: %v", err)
	}
	if err := s.Stop(context.Background(), "t/sleep"); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status("t/sleep"); st != StateStopped {
		t.Fatalf("status after stop = %s", st)
	}
	if _, err := os.Stat(spec.PIDFile); !os.IsNotExist(err) {
		t.Fatal("pid file not removed")
	}
}

func TestStartFailureIncludesLog(t *testing.T) {
	dir := t.TempDir()
	s := New(nil)
	err := s.Start(context.Background(), Spec{
		Name:         "t/fail",
		Path:         "/bin/sh",
		Args:         []string{"-c", "echo boom-from-child; exit 3"},
		LogPath:      filepath.Join(dir, "log"),
		Ready:        func(context.Context) error { return errors.New("never") },
		ReadyTimeout: 2 * time.Second,
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(errs.As(err).Hint, "boom-from-child") {
		t.Fatalf("error should include log tail, got %v", err)
	}
}

func TestRestartOnCrash(t *testing.T) {
	dir := t.TempDir()
	counter := filepath.Join(dir, "count")
	s := New(nil)
	err := s.Start(context.Background(), Spec{
		Name:    "t/crash",
		Path:    "/bin/sh",
		Args:    []string{"-c", "echo x >> " + counter + "; sleep 0.3; exit 1"},
		LogPath: filepath.Join(dir, "log"),
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(counter)
		if strings.Count(string(b), "x") >= 2 {
			_ = s.Stop(context.Background(), "t/crash")
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("process was not restarted")
}

func TestTail(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	_ = os.WriteFile(p, []byte("a\nb\nc\nd\n"), 0o644)
	if got := Tail(p, 2); got != "c\nd" {
		t.Fatalf("Tail = %q", got)
	}
}

// A Stop issued while a crashed process waits out its restart backoff must prevent the restart.
func TestStopDuringRestartBackoff(t *testing.T) {
	dir := t.TempDir()
	counter := filepath.Join(dir, "count")
	s := New(nil)
	if err := s.Start(context.Background(), Spec{
		Name:    "t/backoff",
		Path:    "/bin/sh",
		Args:    []string{"-c", "echo x >> " + counter + "; sleep 0.2; exit 1"},
		LogPath: filepath.Join(dir, "log"),
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond) // crashed; now in the 1s backoff
	if err := s.Stop(context.Background(), "t/backoff"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	b, _ := os.ReadFile(counter)
	if n := strings.Count(string(b), "x"); n != 1 {
		t.Fatalf("process started %d times; the stop during backoff was lost", n)
	}
	if st, _ := s.Status("t/backoff"); st != StateStopped {
		t.Fatalf("state = %s, want stopped", st)
	}
}

// Concurrent Start calls for the same name must launch exactly one process.
func TestConcurrentStartLaunchesOnce(t *testing.T) {
	dir := t.TempDir()
	counter := filepath.Join(dir, "count")
	s := New(nil)
	spec := Spec{
		Name:    "t/once",
		Path:    "/bin/sh",
		Args:    []string{"-c", "echo x >> " + counter + "; exec sleep 30"},
		LogPath: filepath.Join(dir, "log"),
		Ready:   func(context.Context) error { return nil },
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = s.Start(context.Background(), spec) }()
	}
	wg.Wait()
	time.Sleep(200 * time.Millisecond)
	_ = s.Stop(context.Background(), "t/once")
	b, _ := os.ReadFile(counter)
	if n := strings.Count(string(b), "x"); n != 1 {
		t.Fatalf("launched %d processes, want 1", n)
	}
}

// A crash whose restart never becomes ready must be reported as failed, not stopped.
func TestFailedRestartReportsFailed(t *testing.T) {
	dir := t.TempDir()
	allow := filepath.Join(dir, "allow")
	if err := os.WriteFile(allow, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s := New(nil)
	if err := s.Start(context.Background(), Spec{
		Name:    "t/flaky",
		Path:    "/bin/sh",
		Args:    []string{"-c", "sleep 0.3; exit 1"},
		LogPath: filepath.Join(dir, "log"),
		Ready: func(context.Context) error {
			_, err := os.Stat(allow)
			return err
		},
		ReadyTimeout: time.Second,
	}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Stop(context.Background(), "t/flaky") }()
	_ = os.Remove(allow) // the restarted process will never become ready

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		switch st, _ := s.Status("t/flaky"); st {
		case StateFailed:
			return
		case StateStopped:
			t.Fatal("failed restart reported as stopped")
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("restart never settled into failed")
}

func TestParsePSStatComm(t *testing.T) {
	for _, c := range []struct{ in, stat, comm string }{
		{"Ss   /Users/a b/.wpf/runtimes/php/sbin/php-fpm\n", "Ss", "/Users/a b/.wpf/runtimes/php/sbin/php-fpm"},
		{"S mysqld", "S", "mysqld"},
	} {
		stat, comm, ok := parsePSStatComm(c.in)
		if !ok || stat != c.stat || comm != c.comm || filepath.Base(comm) == "b" {
			t.Errorf("parsePSStatComm(%q) = %q, %q, %v", c.in, stat, comm, ok)
		}
	}
	if _, _, ok := parsePSStatComm("Z"); ok {
		t.Error("missing comm must not parse")
	}
}
