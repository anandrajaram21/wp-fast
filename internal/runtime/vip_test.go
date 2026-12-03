package runtime

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/anandrajaram21/wp-fast/internal/paths"
)

func pkt(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }

func TestFindGitRef(t *testing.T) {
	a, b, c, d := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
	adv := pkt("# service=git-upload-pack\n") + "0000" +
		pkt(a+" HEAD\x00multi_ack symref=HEAD:refs/heads/master\n") +
		pkt(a+" refs/heads/master\n") +
		pkt(b+" refs/heads/develop\n") +
		pkt(c+" refs/tags/v1\n") +
		pkt(d+" refs/tags/v1^{}\n") +
		pkt(b+" refs/pull/1/head\n") + "0000"
	tests := []struct{ ref, want string }{
		{"master", a},
		{"develop", b},
		{"v1", d}, // annotated tag resolves to its commit
		{"HEAD", a},
		{"missing", ""},
	}
	for _, tt := range tests {
		got, err := findGitRef(strings.NewReader(adv), tt.ref)
		if got != tt.want || (tt.want == "") != (err != nil) {
			t.Errorf("findGitRef(%q) = %q, %v; want %q", tt.ref, got, err, tt.want)
		}
	}
	if _, err := findGitRef(strings.NewReader("zzzz"), "master"); err == nil {
		t.Error("malformed advertisement must fail")
	}
}

func TestResolveVIPMUPluginsOffline(t *testing.T) {
	m := NewManager(paths.Paths{Home: t.TempDir()}, nil)
	m.Offline = true
	sha := strings.Repeat("ab", 20)
	if got, err := m.ResolveVIPMUPlugins(context.Background(), strings.ToUpper(sha)); err != nil || got != sha {
		t.Fatalf("commit must resolve offline: %q %v", got, err)
	}
	if _, err := m.ResolveVIPMUPlugins(context.Background(), "master"); err == nil {
		t.Fatal("a branch cannot resolve offline")
	}
	for _, bad := range []string{"../x", "-x", "a b"} {
		if _, err := m.ResolveVIPMUPlugins(context.Background(), bad); err == nil {
			t.Errorf("ref %q accepted", bad)
		}
	}
	if _, err := resolveVersion(KindVIPMUPlugins, "master"); err == nil {
		t.Error("installed VIP mu-plugins are addressed by commit")
	}
	if v, err := resolveVersion(KindVIPMUPlugins, sha); err != nil || v != sha {
		t.Errorf("resolveVersion(commit) = %q %v", v, err)
	}
}
