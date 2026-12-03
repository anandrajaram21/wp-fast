package fsutil

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// CopyTree copies src to dst (which must not exist). On macOS it uses APFS clonefile,
// making copies of large trees (WordPress core, database templates) effectively instant.
func CopyTree(src, dst string) error {
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("copy %s: destination %s already exists", src, dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := cloneTree(src, dst); err == nil {
		return nil
	}
	return copyTreeSlow(src, dst)
}

// CopyTreeInto copies the contents of src into the existing directory dst, merging.
// Existing files are replaced; existing directories and symlinked directories are kept.
func CopyTreeInto(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		s, d := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		if info, err := os.Lstat(d); err == nil {
			switch {
			case e.IsDir() && info.IsDir():
				if err := CopyTreeInto(s, d); err != nil {
					return err
				}
				continue
			case e.IsDir() && info.Mode()&os.ModeSymlink != 0:
				// A symlinked directory (e.g. wp-content linked from a separate checkout)
				// is the user's: keep it rather than replace it or write through it.
				continue
			case info.IsDir():
				// Never delete a user's directory to make room for a file.
				return fmt.Errorf("copy %s: %s is a directory; move it aside and retry", s, d)
			default:
				if err := os.Remove(d); err != nil {
					return err
				}
			}
		}
		if err := CopyTree(s, d); err != nil {
			return err
		}
	}
	return nil
}

func copyTreeSlow(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target) //nolint:gosec // G122: local tree copy preserves site symlinks
		case info.Mode().IsRegular():
			return CopyFile(path, target, info.Mode().Perm())
		default:
			return nil // sockets, fifos, etc. are skipped
		}
	})
}

// CopyFile copies a single regular file.
func CopyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
