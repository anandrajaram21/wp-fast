package hosts

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

func TestValidHostname(t *testing.T) {
	cases := map[string]bool{
		"mysite.local":                     true,
		"www.my-site.local":                true,
		"a1.b2.test":                       true,
		"local":                            false,
		"":                                 false,
		"MySite.local":                     false,
		"-bad.local":                       false,
		"bad-.local":                       false,
		"a..local":                         false,
		".local":                           false,
		"site.local.":                      false,
		"sp ace.local":                     false,
		"semi;colon.local":                 false,
		"new\nline.local":                  false,
		"under_score.local":                false,
		strings.Repeat("a", 64) + ".local": false,
		"../etc.local":                     false,
	}
	for h, want := range cases {
		if got := ValidHostname(h); got != want {
			t.Errorf("ValidHostname(%q) = %v, want %v", h, got, want)
		}
	}
}

const base = "127.0.0.1 localhost\n255.255.255.255 broadcasthost\n::1 localhost\n"

func TestRenderAppendAndReplace(t *testing.T) {
	out, err := Render([]byte(base), []string{"b.local", "a.local", "b.local"})
	if err != nil {
		t.Fatal(err)
	}
	want := base + Begin + "\n127.0.0.1 a.local\n::1 a.local\n127.0.0.1 b.local\n::1 b.local\n" + End + "\n"
	if string(out) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	if got := Managed(out); !reflect.DeepEqual(got, []string{"a.local", "b.local"}) {
		t.Fatalf("Managed = %v", got)
	}

	// Content after the block must be preserved when replacing.
	withTail := append(append([]byte{}, out...), []byte("10.0.0.1 nas\n")...)
	out2, err := Render(withTail, []string{"c.local"})
	if err != nil {
		t.Fatal(err)
	}
	want2 := base + Begin + "\n127.0.0.1 c.local\n::1 c.local\n" + End + "\n10.0.0.1 nas\n"
	if string(out2) != want2 {
		t.Fatalf("got:\n%s\nwant:\n%s", out2, want2)
	}

	// Idempotent.
	out3, _ := Render(out2, []string{"c.local"})
	if string(out3) != string(out2) {
		t.Fatal("render not idempotent")
	}
}

func TestRenderRemoveBlock(t *testing.T) {
	withBlock, _ := Render([]byte(base), []string{"a.local"})
	out, err := Render(withBlock, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != base {
		t.Fatalf("got %q, want %q", out, base)
	}
	// Removing when absent is a no-op.
	same, _ := Render([]byte(base), nil)
	if string(same) != base {
		t.Fatal("expected no change")
	}
}

func TestRenderNoTrailingNewline(t *testing.T) {
	orig := "127.0.0.1 localhost"
	out, err := Render([]byte(orig), []string{"a.local"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), orig+"\n"+Begin+"\n") {
		t.Fatalf("got %q", out)
	}
	if got := Managed(out); !reflect.DeepEqual(got, []string{"a.local"}) {
		t.Fatalf("Managed = %v", got)
	}
}

func TestRenderErrors(t *testing.T) {
	if _, err := Render([]byte(base), []string{"bad host"}); err == nil {
		t.Fatal("expected invalid hostname error")
	}
	if _, err := Render([]byte(base+Begin+"\n"), []string{"a.local"}); err == nil {
		t.Fatal("expected malformed block error")
	}
}

func TestManagerSyncWritable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(path, []byte(base), 0o644); err != nil {
		t.Fatal(err)
	}
	m := &Manager{File: path}
	changed, err := m.Sync(context.Background(), []string{"a.local"})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if !m.Lookup("a.local") || m.Lookup("b.local") {
		t.Fatal("lookup mismatch")
	}
	changed, err = m.Sync(context.Background(), []string{"a.local"})
	if err != nil || changed {
		t.Fatalf("second sync changed=%v err=%v", changed, err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v", info.Mode())
	}
}

type recordRunner struct {
	name  string
	args  []string
	stdin string
}

func (r *recordRunner) Run(_ context.Context, stdin io.Reader, name string, args ...string) ([]byte, error) {
	b, _ := io.ReadAll(stdin)
	r.name, r.args, r.stdin = name, args, string(b)
	return nil, nil
}

func readOnlyHosts(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("running as root: read-only files are writable")
	}
	path := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(path, []byte(base), 0o444); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestManagerSyncViaHelper(t *testing.T) {
	path := readOnlyHosts(t)
	helper := filepath.Join(t.TempDir(), "wpf-helper")
	if err := os.WriteFile(helper, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	r := &recordRunner{}
	m := &Manager{File: path, HelperPath: helper, Runner: r}
	changed, err := m.Sync(context.Background(), []string{"b.local", "a.local"})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if r.name != "sudo" || strings.Join(r.args, " ") != "-n -- "+helper+" hosts-sync" {
		t.Fatalf("ran %s %v", r.name, r.args)
	}
	if r.stdin != "a.local\nb.local\n" {
		t.Fatalf("stdin = %q", r.stdin)
	}
}

func TestManagerSyncSetupRequired(t *testing.T) {
	path := readOnlyHosts(t)
	m := &Manager{File: path, HelperPath: filepath.Join(t.TempDir(), "missing")}
	_, err := m.Sync(context.Background(), []string{"a.local"})
	if !errs.Is(err, errs.SetupRequired) {
		t.Fatalf("err = %v", err)
	}
}

func TestFromEnvNeverUsesHelper(t *testing.T) {
	path := readOnlyHosts(t)
	t.Setenv(FileEnv, path)
	m := FromEnv(false)
	if m.File != path || !m.DirectOnly {
		t.Fatalf("FromEnv = %+v", m)
	}
	// Even with a (fake) helper present, an overridden hosts file is never handed to it.
	helper := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.HelperPath = helper
	if _, err := m.Sync(context.Background(), []string{"a.local"}); !errs.Is(err, errs.SetupRequired) {
		t.Fatalf("err = %v", err)
	}
	t.Setenv(FileEnv, "")
	if m := FromEnv(false); m.File != DefaultFile || m.DirectOnly {
		t.Fatalf("default FromEnv = %+v", m)
	}
}
