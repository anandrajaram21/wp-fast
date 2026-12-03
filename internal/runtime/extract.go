package runtime

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ulikunitz/xz"
)

const (
	maxExtractFiles      = 100_000
	maxExtractFileBytes  = 2 << 30 // 2 GiB per file
	maxExtractTotalBytes = 4 << 30 // 4 GiB total (MySQL tarballs unpack to ~1.5 GiB)
)

// extract unpacks a .tar.gz, .tar.xz or .zip archive into dest, stripping leading
// path components. Entries escaping dest (absolute paths, "..", unsafe symlinks) are rejected.
func extract(archive, dest string, strip int) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	switch {
	case strings.HasSuffix(archive, ".zip"):
		return extractZip(archive, root, dest, strip)
	case strings.HasSuffix(archive, ".tar.gz"), strings.HasSuffix(archive, ".tgz"):
		f, err := os.Open(archive)
		if err != nil {
			return err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("%s: %w", archive, err)
		}
		if err := extractTar(gz, root, dest, strip); err != nil {
			_ = gz.Close()
			return err
		}
		if err := finishTarStream(gz); err != nil {
			_ = gz.Close()
			return fmt.Errorf("%s: %w", archive, err)
		}
		return gz.Close()
	case strings.HasSuffix(archive, ".tar.xz"):
		f, err := os.Open(archive)
		if err != nil {
			return err
		}
		defer f.Close()
		xr, err := xz.NewReader(f)
		if err != nil {
			return fmt.Errorf("%s: %w", archive, err)
		}
		if err := extractTar(xr, root, dest, strip); err != nil {
			return err
		}
		if err := finishTarStream(xr); err != nil {
			return fmt.Errorf("%s: %w", archive, err)
		}
		return nil
	}
	return fmt.Errorf("unsupported archive format: %s", archive)
}

// maxTarPadding bounds the zero padding accepted after a tar end-of-archive marker.
// tar(1) pads to a 10 KiB record by default; larger blocking factors stay well below this.
const maxTarPadding = 1 << 20

// finishTarStream consumes the decompressed bytes after the tar end-of-archive marker.
// Real archives are zero-padded to a record boundary, so zeros are accepted; any other
// trailing data is rejected. Reading to EOF also makes gzip and xz verify their checksums.
func finishTarStream(r io.Reader) error {
	buf := make([]byte, 32<<10)
	var total int
	for {
		n, err := r.Read(buf)
		for _, b := range buf[:n] {
			if b != 0 {
				return errors.New("unexpected trailing data after tar stream")
			}
		}
		total += n
		if total > maxTarPadding {
			return errors.New("too much padding after tar stream")
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// targetRel computes the clean relative destination inside root for an archive entry,
// or "" to skip stripped top-level entries.
func targetRel(name string, strip int) (string, error) {
	slash := filepath.ToSlash(name)
	if strings.HasPrefix(slash, "/") {
		return "", fmt.Errorf("archive entry %q is absolute", name)
	}
	trimmed := strings.TrimRight(slash, "/")
	if trimmed == "" {
		return "", nil
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) <= strip {
		return "", nil
	}
	rel := filepath.Clean(filepath.Join(parts[strip:]...))
	if rel == "." {
		return "", nil
	}
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("archive entry %q escapes destination", name)
	}
	return rel, nil
}

func extractTar(r io.Reader, root *os.Root, dest string, strip int) error {
	tr := tar.NewReader(r)
	var files int
	var totalBytes int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		files++
		if files > maxExtractFiles {
			return fmt.Errorf("archive exceeds maximum entry count (%d)", maxExtractFiles)
		}
		rel, err := targetRel(h.Name, strip)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		if err := noSymlinkParents(root, rel); err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(rel, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			mode := os.FileMode(uint32(h.Mode & 0o777)) //nolint:gosec // G115: masked to 9 permission bits
			n, err := writeFileInRoot(root, rel, tr, mode, maxExtractTotalBytes-totalBytes)
			if err != nil {
				return err
			}
			totalBytes += n
		case tar.TypeSymlink:
			if filepath.IsAbs(h.Linkname) {
				return fmt.Errorf("archive symlink %q is absolute", h.Name)
			}
			p := filepath.Join(dest, rel)
			resolved := filepath.Join(filepath.Dir(p), h.Linkname) //nolint:gosec // G305: validated with filepath.IsLocal below
			relTarget, err := filepath.Rel(dest, resolved)
			if err != nil || !filepath.IsLocal(relTarget) {
				return fmt.Errorf("archive symlink %q escapes destination", h.Name)
			}
			// Also ensure symlink target doesn't resolve through an earlier symlink outside dest.
			if dir := filepath.Dir(rel); dir != "." {
				if err := root.MkdirAll(dir, 0o755); err != nil {
					return err
				}
			}
			_ = root.Remove(rel)
			if err := root.Symlink(h.Linkname, rel); err != nil {
				return err
			}
		case tar.TypeLink:
			return fmt.Errorf("archive hardlink %q is not supported", h.Name)
		}
	}
}

// noSymlinkParents rejects writing rel if any parent directory inside root is a symlink.
func noSymlinkParents(root *os.Root, rel string) error {
	dir := filepath.Dir(rel)
	if dir == "." {
		return nil
	}
	cur := ""
	for _, part := range strings.Split(dir, string(filepath.Separator)) {
		if cur == "" {
			cur = part
		} else {
			cur = filepath.Join(cur, part)
		}
		fi, err := root.Lstat(cur)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive entry %q would be written through a symlink", rel)
		}
	}
	return nil
}

func extractZip(archive string, root *os.Root, _ string, strip int) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()
	if len(zr.File) > maxExtractFiles {
		return fmt.Errorf("archive exceeds maximum entry count (%d)", maxExtractFiles)
	}
	var totalBytes int64
	for _, f := range zr.File {
		rel, err := targetRel(f.Name, strip)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		if err := noSymlinkParents(root, rel); err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := root.MkdirAll(rel, 0o755); err != nil {
				return err
			}
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			continue // WordPress archives contain none; skip rather than risk escaping
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		n, err := writeFileInRoot(root, rel, rc, mode, maxExtractTotalBytes-totalBytes)
		_ = rc.Close()
		if err != nil {
			return err
		}
		totalBytes += n
	}
	return nil
}

func writeFileInRoot(root *os.Root, rel string, r io.Reader, mode os.FileMode, remaining int64) (int64, error) {
	if dir := filepath.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return 0, err
		}
	}
	if mode&0o200 == 0 {
		mode |= 0o200 // keep files owner-writable so installs can be removed
	}
	// Remove any existing symlink or file at rel before creating so a symlink is never followed.
	_ = root.Remove(rel)
	f, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return 0, err
	}
	limit := min(remaining, maxExtractFileBytes)
	if limit < 0 {
		_ = f.Close()
		return 0, fmt.Errorf("archive exceeds maximum extracted size")
	}
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	if err != nil {
		_ = f.Close()
		return n, err
	}
	if n > limit {
		_ = f.Close()
		return n, fmt.Errorf("archive entry %q exceeds size limit", rel)
	}
	return n, f.Close()
}
