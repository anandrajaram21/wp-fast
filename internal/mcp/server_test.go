package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anandrajaram21/wp-fast/internal/app"
)

func connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	t.Setenv("WPF_HOME", t.TempDir())
	a, err := app.New(app.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := NewServer(a, "test").Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func errorCode(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if !res.IsError || len(res.Content) == 0 {
		t.Fatalf("expected an error result, got %+v", res)
	}
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &e); err != nil {
		t.Fatalf("error text is not JSON: %v", err)
	}
	return e.Code
}

func TestToolsListed(t *testing.T) {
	cs := connect(t)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*mcp.Tool{}
	for _, tl := range res.Tools {
		got[tl.Name] = tl
	}
	wantTools := []string{
		"site_list", "site_info", "site_create", "site_init", "site_start", "site_stop", "site_restart", "site_delete",
		"site_clone", "site_export", "site_import", "site_set", "wp_cli", "php_eval", "db_query", "db_execute",
		"db_tables", "db_schema", "db_export", "db_import", "search_replace", "login_url", "mail_list",
		"mail_read", "mail_clear", "logs", "doctor", "blueprint_list", "blueprint_save", "blueprint_delete",
		"runtime_list", "config_get", "config_set", "daemon_status",
	}
	for _, name := range wantTools {
		if got[name] == nil {
			t.Errorf("tool %s not listed", name)
		}
	}
	if len(got) != len(wantTools) {
		t.Errorf("got %d tools, want %d", len(got), len(wantTools))
	}
	if a := got["db_query"].Annotations; a == nil || !a.ReadOnlyHint || !a.IdempotentHint {
		t.Error("db_query should be read-only and idempotent")
	}
	if a := got["site_start"].Annotations; a == nil || !a.IdempotentHint || a.DestructiveHint == nil || *a.DestructiveHint {
		t.Error("site_start should be idempotent and non-destructive")
	}
	if a := got["site_delete"].Annotations; a == nil || a.DestructiveHint == nil || !*a.DestructiveHint {
		t.Error("site_delete should be destructive")
	}
	for _, name := range []string{"wp_cli", "php_eval"} {
		a := got[name].Annotations
		if a == nil || a.DestructiveHint == nil || !*a.DestructiveHint || a.OpenWorldHint == nil || !*a.OpenWorldHint {
			t.Errorf("%s should be destructive and open-world", name)
		}
	}
}

func TestSiteListEmpty(t *testing.T) {
	cs := connect(t)
	res := call(t, cs, "site_list", map[string]any{})
	if res.IsError {
		t.Fatalf("site_list failed: %+v", res.Content)
	}
	var out struct {
		Sites []json.RawMessage `json:"sites"`
	}
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &out); err != nil || out.Sites == nil || len(out.Sites) != 0 {
		t.Fatalf("want empty sites array, got %s (%v)", b, err)
	}
}

func TestSiteInfoNotFound(t *testing.T) {
	cs := connect(t)
	if code := errorCode(t, call(t, cs, "site_info", map[string]any{"site": "nope"})); code != "not_found" {
		t.Fatalf("code = %q, want not_found", code)
	}
}

func TestEmptySiteRejected(t *testing.T) {
	cs := connect(t)
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"site_info", map[string]any{"site": ""}},
		{"site_start", map[string]any{"site": "  "}},
		{"db_query", map[string]any{"site": "", "sql": "SELECT 1"}},
		{"wp_cli", map[string]any{"site": "", "args": []string{"core", "version"}}},
		{"logs", map[string]any{"site": ""}},
	} {
		if code := errorCode(t, call(t, cs, tc.name, tc.args)); code != "invalid_input" {
			t.Errorf("%s with empty site: code = %q, want invalid_input", tc.name, code)
		}
	}
}

func TestSiteDeleteRequiresConfirm(t *testing.T) {
	cs := connect(t)
	// Both an explicit false and a missing confirm must give the structured wpf error.
	for _, args := range []map[string]any{{"site": "x", "confirm": false}, {"site": "x"}} {
		if code := errorCode(t, call(t, cs, "site_delete", args)); code != "invalid_input" {
			t.Fatalf("%v: code = %q, want invalid_input", args, code)
		}
	}
}

func TestMailClearAllRequiresConfirm(t *testing.T) {
	cs := connect(t)
	if code := errorCode(t, call(t, cs, "mail_clear", map[string]any{})); code != "invalid_input" {
		t.Fatalf("code = %q, want invalid_input", code)
	}
}

func TestBlueprintDeleteRequiresConfirm(t *testing.T) {
	cs := connect(t)
	for _, args := range []map[string]any{{"name": "base", "confirm": false}, {"name": "base"}} {
		if code := errorCode(t, call(t, cs, "blueprint_delete", args)); code != "invalid_input" {
			t.Fatalf("%v: code = %q, want invalid_input", args, code)
		}
	}
}

func TestNegativeLimitsRejected(t *testing.T) {
	cs := connect(t)
	if code := errorCode(t, call(t, cs, "db_query", map[string]any{"site": "demo", "sql": "SELECT 1", "limit": -5})); code != "invalid_input" {
		t.Fatalf("db_query negative limit: code = %q, want invalid_input", code)
	}
	if code := errorCode(t, call(t, cs, "logs", map[string]any{"site": "demo", "lines": -1})); code != "invalid_input" {
		t.Fatalf("logs negative lines: code = %q, want invalid_input", code)
	}
}

func TestReadOnlySystemTools(t *testing.T) {
	cs := connect(t)
	for _, name := range []string{"blueprint_list", "runtime_list", "config_get", "daemon_status"} {
		res := call(t, cs, name, map[string]any{})
		if res.IsError {
			t.Errorf("%s failed: %+v", name, res.Content)
		}
	}
}

func TestResources(t *testing.T) {
	cs := connect(t)
	ctx := context.Background()
	res, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range res.Resources {
		found = found || r.URI == sitesURI
	}
	if !found {
		t.Fatal("wpf://sites not listed")
	}
	rr, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: sitesURI})
	if err != nil || len(rr.Contents) != 1 {
		t.Fatalf("read %s: %v", sitesURI, err)
	}
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: sitesURI + "/missing"}); err == nil {
		t.Fatal("reading a missing site should fail")
	}
}
