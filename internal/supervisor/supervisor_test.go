package supervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
