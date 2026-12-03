package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anandrajaram21/wp-fast/internal/hosts"
)

// TestMain points wpf at a throwaway hosts file: with `wpf setup` done on the machine, the
// privileged helper would otherwise replace the real /etc/hosts block with test hostnames.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "wpf-hosts-")
	if err != nil {
		panic(err)
	}
	f := filepath.Join(dir, "hosts")
	if err := os.WriteFile(f, []byte("127.0.0.1 localhost\n"), 0o644); err != nil {
		panic(err)
	}
	if err := os.Setenv(hosts.FileEnv, f); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
