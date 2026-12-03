package app

import "testing"

func TestParseAutostartExe(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"launchd", `<dict>
  <key>ProgramArguments</key>
  <array><string>/run/current-system/sw/bin/wpf</string><string>daemon</string><string>run</string></array>
</dict>`, "/run/current-system/sw/bin/wpf"},
		{"launchd escaped", `<key>ProgramArguments</key><array><string>/Users/a &amp; b/wpf</string></array>`, "/Users/a & b/wpf"},
		{"systemd quoted", "[Service]\nExecStart=\"/home/u/.nix-profile/bin/wpf\" daemon run\n", "/home/u/.nix-profile/bin/wpf"},
		{"systemd bare", "[Service]\nExecStart=/usr/local/bin/wpf daemon run\n", "/usr/local/bin/wpf"},
	}
	for _, c := range cases {
		got, ok := parseAutostartExe(c.in)
		if !ok || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, ok, c.want)
		}
	}
	if _, ok := parseAutostartExe("nothing here"); ok {
		t.Error("parsed an exe from a file without one")
	}
}
