package helper

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anandrajaram21/wp-fast/internal/hosts"
)

func useTempHosts(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	testOverride.hostsFile, testOverride.noFlush = path, true
	t.Cleanup(func() { testOverride.hostsFile, testOverride.noFlush = "", false })
	return path
}

func run(stdin string, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := Main(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func TestHostsSync(t *testing.T) {
	path := useTempHosts(t, "127.0.0.1 localhost\n")
	code, out, stderr := run("b.local\n\n  a.local  \n", "hosts-sync")
	if code != 0 || strings.TrimSpace(out) != "updated" {
		t.Fatalf("code=%d out=%q err=%q", code, out, stderr)
	}
	data, _ := os.ReadFile(path)
	if got := hosts.Managed(data); strings.Join(got, ",") != "a.local,b.local" {
		t.Fatalf("managed = %v", got)
	}
	if !strings.HasPrefix(string(data), "127.0.0.1 localhost\n") {
		t.Fatalf("preamble lost: %q", data)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v", info.Mode())
	}
	code, out, _ = run("a.local\nb.local\n", "hosts-sync")
	if code != 0 || strings.TrimSpace(out) != "unchanged" {
		t.Fatalf("second run code=%d out=%q", code, out)
	}
	// Empty input removes the block.
	if code, _, _ = run("", "hosts-sync"); code != 0 {
		t.Fatalf("clear code=%d", code)
	}
	data, _ = os.ReadFile(path)
	if string(data) != "127.0.0.1 localhost\n" {
		t.Fatalf("after clear: %q", data)
	}
}

func TestRejectsInvalidInput(t *testing.T) {
	path := useTempHosts(t, "127.0.0.1 localhost\n")
	for _, in := range []string{"good.local\nevil host\n", "1.2.3.4 x.local\n", "a.local # comment\n", "UPPER.local\n"} {
		if code, _, _ := run(in, "hosts-sync"); code != 2 {
			t.Errorf("input %q: code=%d, want 2", in, code)
		}
	}
	if code, _, _ := run(strings.Repeat("a.local\n", maxInput/8+1), "hosts-sync"); code != 2 {
		t.Errorf("oversized input accepted")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "127.0.0.1 localhost\n" {
		t.Fatalf("file modified: %q", data)
	}
}

func TestUsage(t *testing.T) {
	useTempHosts(t, "")
	for _, args := range [][]string{nil, {"daemon", "run"}, {"hosts-sync", "extra"}, {"--help"}} {
		if code, _, _ := run("", args...); code != 2 {
			t.Errorf("args %v: code=%d, want 2", args, code)
		}
	}
}

func TestSudoersContent(t *testing.T) {
	c, err := SudoersContent("alice")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c, "alice ALL=(root) NOPASSWD: "+InstallPath+" hosts-sync\n") {
		t.Fatalf("content = %q", c)
	}
	for _, bad := range []string{"", "a b", "root\nALL ALL=(ALL) ALL", "x,y", "ALL", "all", "Defaults"} {
		if _, err := SudoersContent(bad); err == nil {
			t.Errorf("accepted user %q", bad)
		}
	}
}

func TestInstallSteps(t *testing.T) {
	steps, err := InstallSteps("/path/to/wpf", "alice")
	if err != nil {
		t.Fatal(err)
	}
	var sawTee, sawVisudo bool
	for i, st := range steps {
		switch st.Args[0] {
		case "tee":
			sawTee = true
			if !strings.Contains(st.Stdin, "alice ALL=(root) NOPASSWD: "+InstallPath+" hosts-sync") {
				t.Fatalf("sudoers content wrong: %q", st.Stdin)
			}
		case "visudo":
			sawVisudo = true
		case "mv":
			if !sawTee || !sawVisudo || i != len(steps)-1 {
				t.Fatal("sudoers must be written by root and validated before it is moved into place")
			}
		}
	}
	if _, err := InstallSteps("/x", "bad user\nALL"); err == nil {
		t.Fatal("unusual user names must be rejected")
	}
}
