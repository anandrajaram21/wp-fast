package services

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/runtime"
)

func TestMyCnfEngineSpecific(t *testing.T) {
	mysql := myCnf(cnfParams{db: &runtime.Database{Engine: "mysql", Version: "8.4.13", BaseDir: "/b"}, datadir: "/d", socket: "/s", port: 10001})
	for _, want := range []string{"mysqlx = OFF", "innodb_redo_log_capacity", "port = 10001", "bind-address = 127.0.0.1"} {
		if !strings.Contains(mysql, want) {
			t.Errorf("mysql cnf missing %q", want)
		}
	}
	if !strings.Contains(mysql, "secure_file_priv = NULL") {
		t.Error("mysql cnf must disable server-side file I/O")
	}
	maria := myCnf(cnfParams{db: &runtime.Database{Engine: "mariadb", Version: "11.4.10", BaseDir: "/b"}, datadir: "/d", socket: "/s", filesDir: "/f"})
	if strings.Contains(maria, "mysqlx") || !strings.Contains(maria, "skip-networking") {
		t.Errorf("mariadb cnf wrong:\n%s", maria)
	}
	// MariaDB refuses to start with secure_file_priv = NULL.
	if strings.Contains(maria, "secure_file_priv = NULL") || !strings.Contains(maria, "secure_file_priv = /f") {
		t.Errorf("mariadb cnf must confine file I/O to filesDir:\n%s", maria)
	}
	old := myCnf(cnfParams{db: &runtime.Database{Engine: "mysql", Version: "8.0.20"}})
	if strings.Contains(old, "innodb_redo_log_capacity") {
		t.Error("redo log capacity must not be set before 8.0.30")
	}
}

func TestVersionAtLeast(t *testing.T) {
	if !versionAtLeast("8.0.30", "8.0.30") || !versionAtLeast("9.1.0", "8.0.30") || versionAtLeast("8.0.29", "8.0.30") {
		t.Fatal("versionAtLeast wrong")
	}
}

func TestWaitForReturnsWhenServerExits(t *testing.T) {
	done := make(chan struct{})
	exitErr := errors.New("exit status 1")
	close(done)
	never := func(context.Context) error { return errors.New("not ready") }
	start := time.Now()
	err := waitFor(context.Background(), time.Minute, done, func() error { return exitErr }, never)
	if !errors.Is(err, exitErr) {
		t.Fatalf("err = %v, want the exit error", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("waitFor did not notice the exit")
	}
	// The exit stays observable afterwards (stop() reads it again after waitFor).
	if err := waitFor(context.Background(), time.Minute, done, func() error { return nil }, never); err == nil {
		t.Fatal("a clean exit during startup must still be an error")
	}
}
