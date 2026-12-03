package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("WPF_HOME", t.TempDir())
	t.Setenv("WPF_NONINTERACTIVE", "1")
	var out, errBuf bytes.Buffer
	code := executeArgs(args, &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestJSONErrorOnUnknownCommandWithEnv(t *testing.T) {
	t.Setenv("WPF_JSON", "1")
	code, stdout, stderr := runCLI(t, "nonexistent")
	if code != 2 {
		t.Fatalf("code = %d, want 2 (stdout=%q stderr=%q)", code, stdout, stderr)
	}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("stdout not JSON: %v (stdout=%q)", err, stdout)
	}
	if env.Error.Code != "usage" {
		t.Fatalf("error.code = %q, want usage", env.Error.Code)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

func TestVersionJSON(t *testing.T) {
	for _, args := range [][]string{{"version", "--json"}, {"--version", "--json"}} {
		code, stdout, _ := runCLI(t, args...)
		if code != 0 {
			t.Fatalf("%v: code = %d, want 0", args, code)
		}
		var out map[string]string
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("%v: stdout not JSON: %v (%q)", args, err, stdout)
		}
		if out["version"] == "" {
			t.Fatalf("%v: empty version in %v", args, out)
		}
	}
}

func TestAgentSkillJSON(t *testing.T) {
	code, stdout, _ := runCLI(t, "agent", "skill", "--json")
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout not JSON: %v", err)
	}
	if !strings.Contains(out["skill"], "wpf") {
		t.Fatalf("unexpected skill output: %q", out["skill"])
	}
}

func TestIncompatibleJSONCommandsFailWithUsage(t *testing.T) {
	cases := [][]string{
		{"logs", "--follow", "--json"},
		{"db", "export", "-", "--json"},
		{"shell", "--json"},
		{"db", "shell", "--json"},
		{"mail", "clear", "--json"},
	}
	for _, args := range cases {
		code, stdout, _ := runCLI(t, args...)
		if code != 2 {
			t.Errorf("%v: code = %d, want 2 (stdout=%q)", args, code, stdout)
			continue
		}
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil || env.Error.Code != "usage" {
			t.Errorf("%v: want JSON usage error, got %q (err=%v)", args, stdout, err)
		}
	}
}

func TestSchemaCommand(t *testing.T) {
	code, stdout, _ := runCLI(t, "schema")
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	var doc struct {
		Commands    []json.RawMessage `json:"commands"`
		GlobalFlags []json.RawMessage `json:"global_flags"`
		EnvVars     map[string]string `json:"env_vars"`
		ExitCodes   map[string]int    `json:"exit_codes"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("schema output not valid JSON: %v", err)
	}
	if len(doc.Commands) == 0 || len(doc.GlobalFlags) == 0 || len(doc.EnvVars) == 0 {
		t.Fatalf("incomplete schema: cmds=%d flags=%d env=%d", len(doc.Commands), len(doc.GlobalFlags), len(doc.EnvVars))
	}
	if doc.ExitCodes["cancelled"] != 130 || doc.ExitCodes["usage"] != 2 {
		t.Fatalf("unexpected exit_codes: %v", doc.ExitCodes)
	}
}

func TestSplitSiteFlag(t *testing.T) {
	e := &env{}
	got, err := splitSiteFlag(e, []string{"-s", "shop", "--json=true", "-q", "--", "--site=ignored", "plugin", "list"})
	if err != nil {
		t.Fatal(err)
	}
	if e.site != "shop" || !e.json || !e.quiet {
		t.Fatalf("unexpected env: %+v", e)
	}
	want := []string{"--site=ignored", "plugin", "list"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := splitSiteFlag(&env{}, []string{"--site"}); err == nil {
		t.Fatal("expected error for missing --site value")
	}
}

func TestBoolFlag(t *testing.T) {
	if v, err := boolFlag("https", "", false); err != nil || v != nil {
		t.Fatalf("unchanged empty: got (%v, %v), want (nil, nil)", v, err)
	}
	if _, err := boolFlag("https", "", true); err == nil {
		t.Fatal("changed empty should fail")
	}
	v, err := boolFlag("https", "off", true)
	if err != nil || v == nil || *v {
		t.Fatalf("off: got (%v, %v), want (false, nil)", v, err)
	}
}

func TestTruncateRunes(t *testing.T) {
	got := truncateRunes("héllo wörld", 6)
	if got != "hél..." {
		t.Fatalf("got %q, want %q", got, "hél...")
	}
	if truncateRunes("short", 10) != "short" {
		t.Fatal("short string should not be truncated")
	}
}

// --json must always yield one JSON document on stdout, even for command groups invoked
// without a subcommand and when flag parsing fails before --json is reached.
func TestJSONForGroupsAndEarlyFlagErrors(t *testing.T) {
	for _, args := range [][]string{
		{"--json"},
		{"db", "--json"},
		{"config", "--json"},
		{"mail", "--json"},
		{"list", "--bogus", "--json"},
		{"bogus", "--json"},
	} {
		code, stdout, stderr := runCLI(t, args...)
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil || env.Error.Code != "usage" || code != 2 {
			t.Errorf("%v: code=%d stdout=%q stderr=%q (json err %v)", args, code, stdout, stderr, err)
		}
	}
	// Help that was asked for is still help, and groups stay plain text without --json.
	if code, stdout, _ := runCLI(t, "db", "--help", "--json"); code != 0 || !strings.Contains(stdout, "Usage") {
		t.Errorf("db --help --json: code=%d stdout=%q", code, stdout)
	}
	if code, stdout, _ := runCLI(t, "db"); code != 0 || !strings.Contains(stdout, "Usage") {
		t.Errorf("db: code=%d stdout=%q", code, stdout)
	}
}

func TestArgsWantJSON(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"list"}, false},
		{[]string{"list", "--json"}, true},
		{[]string{"--json=false", "list"}, false},
		{[]string{"--json", "--json=false"}, false},
		{[]string{"wp", "--", "--json"}, false},
	} {
		if got := argsWantJSON(c.args); got != c.want {
			t.Errorf("argsWantJSON(%v) = %v, want %v", c.args, got, c.want)
		}
	}
}
