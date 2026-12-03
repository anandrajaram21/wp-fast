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

func TestCopyTreeIntoKeepsUserDirsAndSymlinks(t *testing.T) {
	base := t.TempDir()
	src, dst, linked := filepath.Join(base, "core"), filepath.Join(base, "webroot"), filepath.Join(base, "content")
	for _, d := range []string{filepath.Join(src, "wp-content", "themes"), dst, linked} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		filepath.Join(src, "index.php"):                     "core",
		filepath.Join(src, "wp-content", "themes", "t.php"): "stock",
		filepath.Join(dst, "index.php"):                     "old",
		filepath.Join(linked, "mine.php"):                   "user",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(linked, filepath.Join(dst, "wp-content")); err != nil {
		t.Fatal(err)
	}
	if err := CopyTreeInto(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "index.php")); string(b) != "core" {
		t.Errorf("existing file not replaced: %q", b)
	}
	if fi, err := os.Lstat(filepath.Join(dst, "wp-content")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlinked wp-content was replaced")
	}
	if _, err := os.Stat(filepath.Join(linked, "themes")); !os.IsNotExist(err) {
		t.Error("copy wrote through the symlink into the linked directory")
	}

	// A user directory where core has a file is an error, never deleted.
	if err := os.Mkdir(filepath.Join(dst, "license.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "license.txt"), []byte("gpl"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CopyTreeInto(src, dst); err == nil {
		t.Fatal("replacing a directory with a file must fail")
	}
	if fi, err := os.Stat(filepath.Join(dst, "license.txt")); err != nil || !fi.IsDir() {
		t.Fatal("user directory was removed")
	}
}
