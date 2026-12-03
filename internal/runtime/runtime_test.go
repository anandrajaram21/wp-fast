package runtime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	cases := []struct {
		kind Kind
		in   string
		want string
		err  bool
	}{
		{KindPHP, "8.4", phpVersions["8.4"], false},
		{KindPHP, "8.3.1", "8.3.1", false},
		{KindPHP, "7", "", true},
		{KindMySQL, "8.4", mysqlVersions["8.4"], false},
		{KindMariaDB, "11.4", mariadbVersions["11.4"], false},
	}
	for _, c := range cases {
		got, err := resolveVersion(c.kind, c.in)
		if (err != nil) != c.err || got != c.want {
			t.Errorf("resolveVersion(%s, %q) = %q, %v; want %q, err=%v", c.kind, c.in, got, err, c.want, c.err)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	if compareVersions("8.10", "8.9") != 1 || compareVersions("8.4.1", "8.4.1") != 0 || compareVersions("11.4", "11.8") != -1 {
		t.Fatal("compareVersions ordering wrong")
	}
}

func TestParseServerVersion(t *testing.T) {
	for in, want := range map[string]string{
		"/usr/sbin/mysqld  Ver 8.4.3 for macos14 on arm64 (MySQL Community Server - GPL)": "8.4.3",
		"mariadbd  Ver 11.4.2-MariaDB for Linux on x86_64 (MariaDB Server)":               "11.4.2",
	} {
		if got := parseServerVersion(in); got != want {
			t.Errorf("parseServerVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func tarGz(t *testing.T, entries []tar.Header, bodies map[string]string) string {
	t.Helper()
	return tarGzTrailer(t, entries, bodies, nil)
}

// tarGzTrailer builds a .tar.gz whose decompressed stream has trailer appended after the
// tar end-of-archive marker (tar(1) pads archives with zeros to a 10 KiB record).
func tarGzTrailer(t *testing.T, entries []tar.Header, bodies map[string]string, trailer []byte) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		h := h
		body := bodies[h.Name]
		h.Size = int64(len(body))
		if h.Typeflag == tar.TypeSymlink || h.Typeflag == tar.TypeLink || h.Typeflag == tar.TypeDir {
			h.Size = 0
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	tw.Close()
	if _, err := gz.Write(trailer); err != nil {
		t.Fatal(err)
	}
	gz.Close()
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExtractStripAndSymlink(t *testing.T) {
	archive := tarGz(t, []tar.Header{
		{Name: "top/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "top/bin/mysqld", Typeflag: tar.TypeReg, Mode: 0o755},
		{Name: "top/lib/libx.dylib", Typeflag: tar.TypeSymlink, Linkname: "libx.1.dylib"},
	}, map[string]string{"top/bin/mysqld": "binary"})
	dest := t.TempDir()
	if err := extract(archive, dest, 1); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "bin", "mysqld")); err != nil || string(b) != "binary" {
		t.Fatalf("mysqld not extracted: %v", err)
	}
	if l, err := os.Readlink(filepath.Join(dest, "lib", "libx.dylib")); err != nil || l != "libx.1.dylib" {
		t.Fatalf("symlink wrong: %q %v", l, err)
	}
}

func TestExtractTrailer(t *testing.T) {
	entries := []tar.Header{{Name: "f", Typeflag: tar.TypeReg, Mode: 0o644}}
	bodies := map[string]string{"f": "x"}
	cases := []struct {
		name    string
		trailer []byte
		ok      bool
	}{
		{"none", nil, true},
		{"record padding", make([]byte, 9*1024), true},
		{"garbage", []byte("not padding"), false},
		{"excessive padding", make([]byte, maxTarPadding+1), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := extract(tarGzTrailer(t, entries, bodies, c.trailer), t.TempDir(), 0)
			if (err == nil) != c.ok {
				t.Fatalf("extract err = %v, want ok=%v", err, c.ok)
			}
		})
	}
}

func TestExtractRejectsEscapes(t *testing.T) {
	for _, h := range []tar.Header{
		{Name: "../evil", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "/etc/passwd", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "x/link", Typeflag: tar.TypeSymlink, Linkname: "../../etc/passwd"},
		{Name: "x/abs", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "x/hard", Typeflag: tar.TypeLink, Linkname: "a"},
	} {
		archive := tarGz(t, []tar.Header{h}, map[string]string{h.Name: "x"})
		if err := extract(archive, t.TempDir(), 0); err == nil {
			t.Errorf("entry %q (%q) should be rejected", h.Name, h.Linkname)
		}
	}
}

func TestExtractRejectsSymlinkChains(t *testing.T) {
	archive := tarGz(t, []tar.Header{
		{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "."},
		{Name: "a/b", Typeflag: tar.TypeSymlink, Linkname: ".."},
		{Name: "b/x", Typeflag: tar.TypeReg, Mode: 0o644},
	}, map[string]string{"b/x": "escaped"})
	if err := extract(archive, t.TempDir(), 0); err == nil {
		t.Fatal("writing through a symlink chain must be rejected")
	}
}
