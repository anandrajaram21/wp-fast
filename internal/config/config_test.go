package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsAndPartialFile(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(filepath.Join(dir, "missing.json"))
	if err != nil || c.TLD != "local" || c.HTTPSPort != 443 || !c.HTTPSByDefault() {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	p := filepath.Join(dir, "config.json")
	_ = os.WriteFile(p, []byte(`{"default_php":"8.3","https_port":8443,"default_https":false}`), 0o644)
	c, err = Load(p)
	if err != nil || c.DefaultPHP != "8.3" || c.HTTPSPort != 8443 || c.HTTPPort != 80 || c.HTTPSByDefault() {
		t.Fatalf("partial: %+v %v", c, err)
	}
}

func TestValidate(t *testing.T) {
	c := Defaults()
	c.TLD = "Not Valid"
	if c.Validate() == nil {
		t.Error("bad tld accepted")
	}
	c = Defaults()
	c.HTTPPort = 70000
	if c.Validate() == nil {
		t.Error("bad port accepted")
	}
}
