//go:build integration

// Integration test: creates real sites with native PHP + MySQL and talks to them over HTTPS.
// Run with `just test-integration`. Set WPF_TEST_HOME to reuse downloaded runtimes between runs.
package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/config"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

func TestSiteLifecycle(t *testing.T) {
	home := os.Getenv("WPF_TEST_HOME")
	if home == "" {
		home = "/tmp/wpf-integration-home"
	}
	t.Setenv("WPF_HOME", home)
	_ = os.MkdirAll(home, 0o755)
	// Never touch the real /etc/hosts (the helper would replace its wpf block with test names).
	hostsFile := filepath.Join(home, "hosts")
	if err := os.WriteFile(hostsFile, []byte("127.0.0.1 localhost\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WPF_HOSTS_FILE", hostsFile)
	cfg := config.Defaults()
	cfg.HTTPPort, cfg.HTTPSPort, cfg.MailHTTPPort, cfg.MailSMTPPort, cfg.FirstDBPort = 18080, 18443, 18025, 11025, 20000
	if err := config.Save(filepath.Join(home, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	// The daemon is spawned as a separate process, so build the real binary for it.
	bin := filepath.Join(t.TempDir(), "wpf")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "../../cmd/wpf").CombinedOutput(); err != nil {
		t.Fatalf("build wpf: %v\n%s", err, out)
	}
	t.Setenv("WPF_EXE", bin)

	a, err := New(Options{Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	sites, err := os.MkdirTemp("/tmp", "wpf-it-")
	if err != nil {
		t.Fatal(err)
	}
	a.Cwd = sites
	t.Cleanup(func() {
		_ = a.Daemon.Shutdown(context.Background(), false)
		_ = os.RemoveAll(sites)
	})

	res, err := a.Create(ctx, CreateOptions{Name: "ittest"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if res.Site.Status != "running" || res.Site.URL != "https://ittest.local:18443" {
		t.Fatalf("unexpected site: %+v", res.Site)
	}

	client := httpsClient(t, filepath.Join(home, "ca", "rootCA.pem"))
	body := get(t, client, res.Site.URL+"/")
	if !strings.Contains(body, "<title>ittest") {
		t.Fatalf("home page missing title: %.200s", body)
	}
	if got := get(t, client, res.Site.URL+"/wp-json/"); !strings.Contains(got, `"name":"ittest"`) {
		t.Fatalf("REST API: %.200s", got)
	}

	out, err := a.WPCapture(ctx, "ittest", []string{"option", "get", "blogname"})
	if err != nil || strings.TrimSpace(out.Stdout) != "ittest" {
		t.Fatalf("wp option get: %+v %v", out, err)
	}
	q, err := a.Query(ctx, "ittest", "SELECT option_value FROM wp_options WHERE option_name='siteurl'", true, 10)
	if err != nil || q.RowCount != 1 || q.Rows[0]["option_value"] != res.Site.URL {
		t.Fatalf("query: %+v %v", q, err)
	}
	if _, err := a.Query(ctx, "ittest", "DELETE FROM wp_options", true, 0); err == nil {
		t.Fatal("read-only query allowed a write")
	}

	login, err := a.Login(ctx, "ittest", "", "")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Get(login.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || !strings.Contains(resp.Header.Get("Location"), "/wp-admin/") {
		t.Fatalf("login link: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	if _, err := a.EvalPHP(ctx, "ittest", `wp_mail("x@example.com", "it-mail", "hello");`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	msgs, err := a.MailList(ctx, "ittest", 10)
	if err != nil || len(msgs) == 0 || msgs[0].Subject != "it-mail" {
		t.Fatalf("mail: %+v %v", msgs, err)
	}

	clone, err := a.CloneSite(ctx, "ittest", CreateOptions{Name: "ittest-copy"})
	if err != nil {
		t.Fatalf("clone: %v", err)
	}
	if got := get(t, client, clone.Site.URL+"/wp-json/"); !strings.Contains(got, "ittest-copy.local") {
		t.Fatalf("clone URLs not rewritten: %.200s", got)
	}

	off := false
	set, err := a.Set(ctx, "ittest-copy", SetOptions{HTTPS: &off})
	if err != nil || set.Site.URL != "http://ittest-copy.local:18080" {
		t.Fatalf("set https off: %+v %v", set, err)
	}

	// WordPress VIP: a multisite VIP site from scratch, then a regular site converted on and off.
	vip, err := a.Create(ctx, CreateOptions{Name: "itvip", VIP: true, Multisite: site.MultisiteSubdirectory})
	if err != nil {
		t.Fatalf("create VIP: %v", err)
	}
	if vip.Site.Platform != site.PlatformVIP || vip.Site.VIP == nil || len(vip.Site.VIP.MUPlugins) != 40 || vip.Site.VIP.MUPluginsInstalled != vip.Site.VIP.MUPlugins {
		t.Fatalf("VIP info: %+v", vip.Site.VIP)
	}
	if vip.Admin == nil || vip.Admin.User != vipAdminUser {
		t.Fatalf("VIP admin: %+v", vip.Admin)
	}
	get(t, client, vip.Site.URL+"/")
	if got := get(t, client, vip.Site.URL+"/wp-json/"); !strings.Contains(got, `"vip\/v1"`) {
		t.Fatalf("vip/v1 REST namespace missing: %.300s", got)
	}
	const probe = `echo json_encode([defined("VIP_GO_APP_ENVIRONMENT"), function_exists("wpcom_vip_load_plugin"), defined("SUNRISE")]);`
	if out, err := a.EvalPHP(ctx, "itvip", probe); err != nil || strings.TrimSpace(out.Stdout) != "[true,true,true]" {
		t.Fatalf("VIP eval: %+v %v", out, err)
	}

	on, offVIP := true, false
	if res, err := a.Set(ctx, "ittest-copy", SetOptions{VIP: &on}); err != nil || res.Site.Platform != site.PlatformVIP {
		t.Fatalf("set --vip on: %+v %v", res, err)
	}
	if out, err := a.EvalPHP(ctx, "ittest-copy", probe); err != nil || strings.TrimSpace(out.Stdout) != "[true,true,false]" {
		t.Fatalf("converted VIP eval: %+v %v", out, err)
	}
	res2, err := a.Set(ctx, "ittest-copy", SetOptions{VIP: &offVIP})
	if err != nil || res2.Site.Platform != "" || res2.Site.VIP != nil {
		t.Fatalf("set --vip off: %+v %v", res2, err)
	}
	if out, err := a.EvalPHP(ctx, "ittest-copy", probe); err != nil || strings.TrimSpace(out.Stdout) != "[false,false,false]" {
		t.Fatalf("VIP off eval: %+v %v", out, err)
	}
	get(t, client, res2.Site.URL+"/")

	for _, name := range []string{"ittest", "ittest-copy", "itvip"} {
		if _, err := a.Delete(ctx, name, false); err != nil {
			t.Fatalf("delete %s: %v", name, err)
		}
	}
	if list, _ := a.List(ctx); len(list) != 0 {
		t.Fatalf("sites left after delete: %+v", list)
	}
}

func httpsClient(t *testing.T, caFile string) *http.Client {
	pem, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pem)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, _ := net.SplitHostPort(addr)
			return dialer.DialContext(ctx, network, "127.0.0.1:"+port) // no /etc/hosts needed
		},
	}
	return &http.Client{Transport: tr, Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func get(t *testing.T, c *http.Client, url string) string {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	return string(b)
}
