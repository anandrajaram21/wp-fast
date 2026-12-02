package fsutil

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteFileAtomicAndJSON(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nested", "f.json")
	if err := WriteJSON(p, map[string]int{"a": 1}, 0o600); err != nil {
		t.Fatal(err)
	}
	var v map[string]int
	if err := ReadJSON(p, &v); err != nil || v["a"] != 1 {
		t.Fatalf("read back: %v %v", v, err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("perm = %v", fi.Mode().Perm())
	}
}

func TestCopyTree(t *testing.T) {
	src := t.TempDir()
	_ = os.MkdirAll(filepath.Join(src, "a", "b"), 0o755)
	_ = os.WriteFile(filepath.Join(src, "a", "b", "f.txt"), []byte("hi"), 0o644)
	_ = os.Symlink("b/f.txt", filepath.Join(src, "a", "link"))
	dst := filepath.Join(t.TempDir(), "copy")
	if err := CopyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "a", "b", "f.txt")); err != nil || string(b) != "hi" {
		t.Fatalf("file not copied: %v", err)
	}
	if l, err := os.Readlink(filepath.Join(dst, "a", "link")); err != nil || l != "b/f.txt" {
		t.Fatalf("symlink not preserved: %q %v", l, err)
	}
	if err := CopyTree(src, dst); err == nil {
		t.Fatal("copying onto an existing destination must fail")
	}
	if err := copyTreeSlow(src, filepath.Join(t.TempDir(), "slow")); err != nil {
		t.Fatalf("portable copy: %v", err)
	}
}

func TestLockExcludes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	l, err := AcquireLock(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := AcquireLock(ctx, p); err == nil {
		t.Fatal("second lock should block until timeout")
	}
	l.Release()
	l2, err := AcquireLock(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	l2.Release()
}

func TestIsDirEmpty(t *testing.T) {
	d := t.TempDir()
	if e, _ := IsDirEmpty(d); !e {
		t.Fatal("new dir should be empty")
	}
	_ = os.WriteFile(filepath.Join(d, ".DS_Store"), nil, 0o644)
	if e, _ := IsDirEmpty(d); !e {
		t.Fatal(".DS_Store should be ignored")
	}
	if e, _ := IsDirEmpty(filepath.Join(d, "missing")); !e {
		t.Fatal("missing dir counts as empty")
	}
}
