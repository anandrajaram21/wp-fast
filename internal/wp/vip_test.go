package wp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVIPConfigRoundTrip(t *testing.T) {
	site := t.TempDir()
	webroot := filepath.Join(site, "app", "public")
	if err := os.MkdirAll(webroot, 0o755); err != nil {
		t.Fatal(err)
	}
	orig, err := GenerateConfig(ConfigOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(webroot, "wp-config.php")
	if err := os.WriteFile(cfg, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AddMultisiteConstants(cfg, "net.local", false); err != nil {
		t.Fatal(err)
	}
	withMS, _ := os.ReadFile(cfg)
	o := VIPConfigOptions{WebRoot: webroot, SiteDir: site}
	if changed, err := SetVIPConfig(cfg, o); err != nil || !changed {
		t.Fatalf("SetVIPConfig: changed=%v err=%v", changed, err)
	}
	if changed, err := SetVIPConfig(cfg, o); err != nil || changed {
		t.Fatalf("second SetVIPConfig must be a no-op: changed=%v err=%v", changed, err)
	}
	b, _ := os.ReadFile(cfg)
	src := string(b)
	if !HasVIPConfig(cfg) || !IsMultisiteConfig(cfg) {
		t.Fatal("VIP block or multisite constants missing")
	}
	order := []string{"$table_prefix", vipBlockBegin, "VIP_GO_APP_ENVIRONMENT", "000-pre-vip-config/requires.php", "vip-config/vip-config.php", vipBlockEnd, "define( 'MULTISITE'", vipSunriseTag, "wp-settings.php"}
	last := -1
	for _, s := range order {
		i := strings.Index(src, s)
		if i <= last {
			t.Fatalf("%q out of order (at %d, previous at %d)", s, i, last)
		}
		last = i
	}
	if !strings.Contains(src, "define( 'WPVIP_INTEGRATIONS_CONFIG_DIR', __DIR__ . '/../../conf/vip/integrations-config' )") {
		t.Errorf("integrations dir not relative to wp-config.php:\n%s", src)
	}
	if before, _, ok := strings.Cut(src, vipSunriseLine); !ok || strings.Contains(before, "'SUNRISE'") {
		t.Error("SUNRISE must not be defined before MULTISITE (WordPress would treat the install as a multisite)")
	}
	if requireOnceRe.FindStringIndex(src)[0] < strings.Index(src, vipBlockEnd) {
		t.Error("VIP block lines must not start with require_once (AddMultisiteConstants anchors on it)")
	}
	if err := RemoveVIPConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(cfg); string(after) != string(withMS) {
		t.Fatalf("RemoveVIPConfig did not restore the file:\n%s", after)
	}
}

func TestVIPConfigGuardsLegacyDebugDefines(t *testing.T) {
	webroot := t.TempDir()
	cfg := filepath.Join(webroot, "wp-config.php")
	legacy := "<?php\n$table_prefix = 'wp_';\n\ndefine( 'WP_ENVIRONMENT_TYPE', 'local' );\ndefine( 'WP_DEBUG', false );\ndefine( 'WP_DEBUG_LOG', false );\ndefine( 'WP_DEBUG_DISPLAY', false );\n\nrequire_once ABSPATH . 'wp-settings.php';\n"
	if err := os.WriteFile(cfg, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SetVIPConfig(cfg, VIPConfigOptions{WebRoot: webroot, SiteDir: webroot}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(cfg)
	for _, c := range []string{"WP_ENVIRONMENT_TYPE", "WP_DEBUG", "WP_DEBUG_LOG", "WP_DEBUG_DISPLAY"} {
		if !strings.Contains(string(b), "defined( '"+c+"' ) || define( '"+c+"',") {
			t.Errorf("%s is still defined unguarded after the VIP block:\n%s", c, b)
		}
	}
	if changed, err := SetVIPConfig(cfg, VIPConfigOptions{WebRoot: webroot, SiteDir: webroot}); err != nil || changed {
		t.Fatalf("second SetVIPConfig must be a no-op: changed=%v err=%v", changed, err)
	}
}

func TestVIPMarkerAndSunrise(t *testing.T) {
	webroot := t.TempDir()
	if err := os.MkdirAll(MUPluginsDir(webroot), 0o755); err != nil {
		t.Fatal(err)
	}
	if VIPMUPluginsCommit(webroot) != "" {
		t.Fatal("no marker yet")
	}
	sha := strings.Repeat("a", 40)
	if err := WriteVIPMarker(webroot, sha); err != nil || VIPMUPluginsCommit(webroot) != sha {
		t.Fatalf("marker: %v", err)
	}
	if err := os.WriteFile(SunrisePath(webroot), []byte("<?php // mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if IsWPFSunrise(webroot) {
		t.Fatal("a user's sunrise.php is not wpf's")
	}
	if err := WriteSunrise(webroot); err != nil || !IsWPFSunrise(webroot) {
		t.Fatalf("sunrise: %v", err)
	}
	if err := InstallVIPMUPlugin(webroot); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(MUPluginsDir(webroot), VIPMUPluginFile)); err != nil {
		t.Fatal(err)
	}
}
