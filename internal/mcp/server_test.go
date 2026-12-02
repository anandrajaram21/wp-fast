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
	for _, name := range []string{
		"site_list", "site_info", "site_create", "site_start", "site_stop", "site_restart", "site_delete",
		"site_clone", "site_export", "site_import", "site_set", "wp_cli", "php_eval", "db_query", "db_execute",
		"db_tables", "db_schema", "db_export", "db_import", "search_replace", "login_url", "mail_list",
		"mail_read", "mail_clear", "logs", "doctor", "blueprint_list", "blueprint_save",
	} {
		if got[name] == nil {
			t.Errorf("tool %s not listed", name)
		}
	}
	if len(got) != 28 {
		t.Errorf("got %d tools, want 28", len(got))
	}
	if a := got["db_query"].Annotations; a == nil || !a.ReadOnlyHint {
		t.Error("db_query should be read-only")
	}
	if a := got["site_delete"].Annotations; a == nil || a.DestructiveHint == nil || !*a.DestructiveHint {
		t.Error("site_delete should be destructive")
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

func TestSiteDeleteRequiresConfirm(t *testing.T) {
	cs := connect(t)
	if code := errorCode(t, call(t, cs, "site_delete", map[string]any{"site": "x", "confirm": false})); code != "invalid_input" {
		t.Fatalf("code = %q, want invalid_input", code)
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
