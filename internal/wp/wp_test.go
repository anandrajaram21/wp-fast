package wp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGenerateConfig(t *testing.T) {
	b, err := GenerateConfig(ConfigOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"define( 'DB_NAME', 'local' );", "define( 'DB_HOST', 'localhost' );", "$table_prefix = 'wp_';", "WP_ENVIRONMENT_TYPE", "NONCE_SALT"} {
		if !strings.Contains(s, want) {
			t.Errorf("config missing %q", want)
		}
	}
	if strings.Contains(s, "put your unique phrase here") {
		t.Error("salts not generated")
	}
	if _, err := GenerateConfig(ConfigOptions{TablePrefix: "x'; evil"}); err == nil {
		t.Error("invalid prefix accepted")
	}
}

func TestReplaceDefine(t *testing.T) {
	src := `define('DB_PASSWORD', 'it\'s)secret'); define( "DB_HOST", "db:3306" );`
	out := replaceDefine(replaceDefine(src, "DB_PASSWORD", "root"), "DB_HOST", "localhost")
	want := `define('DB_PASSWORD', 'root'); define( "DB_HOST", "localhost" );`
	if out != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}
}

func TestPatchDBSettings(t *testing.T) {
	p := filepath.Join(t.TempDir(), "wp-config.php")
	_ = os.WriteFile(p, []byte("<?php\ndefine('DB_NAME','prod');\ndefine('DB_USER','u');\n$table_prefix = 'abc_';\n"), 0o644)
	prefix, err := PatchDBSettings(p)
	if err != nil || prefix != "abc_" {
		t.Fatalf("prefix=%q err=%v", prefix, err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "define('DB_NAME','local')") {
		t.Fatalf("not patched: %s", b)
	}
}

func TestLoginToken(t *testing.T) {
	dir := t.TempDir()
	l, err := IssueLoginToken(dir, "admin", "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Token) != 64 {
		t.Fatalf("token length %d", len(l.Token))
	}
	b, err := os.ReadFile(filepath.Join(dir, sha256Hex(l.Token)+".json"))
	if err != nil || !strings.Contains(string(b), `"user":"admin"`) {
		t.Fatalf("token file wrong: %s %v", b, err)
	}
}
