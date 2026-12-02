package certs

import (
	"context"
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

func newCA(t *testing.T) (*Authority, string) {
	t.Helper()
	dir := t.TempDir()
	a, created, err := LoadOrCreate(dir)
	if err != nil || !created {
		t.Fatalf("LoadOrCreate: created=%v err=%v", created, err)
	}
	return a, dir
}

func TestLoadMissing(t *testing.T) {
	if _, err := Load(t.TempDir()); !errs.Is(err, errs.SetupRequired) {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateAndReload(t *testing.T) {
	a, dir := newCA(t)
	if !a.Cert().IsCA || a.Cert().MaxPathLen != 0 || !a.Cert().MaxPathLenZero {
		t.Fatal("CA constraints not set")
	}
	if got := a.Cert().PermittedDNSDomains; !a.Cert().PermittedDNSDomainsCritical || len(got) == 0 || got[0] != "local" {
		t.Fatalf("CA must be name-constrained to local TLDs, got %v", got)
	}
	if _, err := a.Issue("www.google.com"); err == nil {
		t.Fatal("issuing for a public domain must be refused")
	}
	if !strings.HasPrefix(a.Cert().Subject.CommonName, "wpf local development CA (") {
		t.Fatalf("CN = %q", a.Cert().Subject.CommonName)
	}
	info, err := os.Stat(filepath.Join(dir, caKeyFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key perms: %v %v", info.Mode(), err)
	}
	b, created, err := LoadOrCreate(dir)
	if err != nil || created {
		t.Fatalf("reload created=%v err=%v", created, err)
	}
	if b.Fingerprint() != a.Fingerprint() || len(a.Fingerprint()) != 64 {
		t.Fatal("fingerprint mismatch after reload")
	}
}

func verify(t *testing.T, a *Authority, leaf *x509.Certificate, name string) {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(a.Cert())
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: name}); err != nil {
		t.Fatalf("verify %s: %v", name, err)
	}
}

func TestIssue(t *testing.T) {
	a, dir := newCA(t)
	c, err := a.Issue("mysite.local")
	if err != nil {
		t.Fatal(err)
	}
	verify(t, a, c.Leaf, "mysite.local")
	verify(t, a, c.Leaf, "blog.mysite.local")
	if d := time.Until(c.Leaf.NotAfter); d > 825*24*time.Hour || d < 790*24*time.Hour {
		t.Fatalf("validity %v", d)
	}
	if _, err := os.Stat(filepath.Join(dir, "certs", "mysite.local-key.pem")); err != nil {
		t.Fatal("leaf not cached on disk")
	}
	again, _ := a.Issue("MySite.local.")
	if again != c {
		t.Fatal("expected in-memory cache hit")
	}

	// A fresh Authority loads the leaf from disk rather than minting a new one.
	b, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	fromDisk, err := b.Issue("mysite.local")
	if err != nil {
		t.Fatal(err)
	}
	if !fromDisk.Leaf.Equal(c.Leaf) {
		t.Fatal("expected disk cache hit")
	}
}

func TestIssueRejectsBadHost(t *testing.T) {
	a, _ := newCA(t)
	for _, h := range []string{"", "../evil.local", "local", "a b.local"} {
		if _, err := a.Issue(h); err == nil {
			t.Errorf("Issue(%q) succeeded", h)
		}
	}
}

func TestIssueReplacesForeignLeaf(t *testing.T) {
	a, dir := newCA(t)
	if _, err := a.Issue("x.local"); err != nil {
		t.Fatal(err)
	}
	// Replace the CA: the cached leaf on disk is no longer signed by it.
	for _, f := range []string{caCertFile, caKeyFile} {
		_ = os.Remove(filepath.Join(dir, f))
	}
	b, _, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.Issue("x.local")
	if err != nil {
		t.Fatal(err)
	}
	verify(t, b, c.Leaf, "x.local")
}

func TestConcurrentIssue(t *testing.T) {
	a, _ := newCA(t)
	var wg sync.WaitGroup
	results := make([][]byte, 32)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, err := a.Issue("concurrent.local")
			if err != nil {
				t.Error(err)
				return
			}
			results[i] = c.Leaf.Raw
		}(i)
	}
	wg.Wait()
	for _, r := range results[1:] {
		if string(r) != string(results[0]) {
			t.Fatal("concurrent issuance minted different certificates")
		}
	}
}

func TestWriteBundle(t *testing.T) {
	a, dir := newCA(t)
	path := filepath.Join(dir, "bundle.pem")
	if err := WriteBundle(a, path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), string(a.PEM())) {
		t.Fatal("bundle missing local CA")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		t.Fatal("bundle not parseable")
	}
}

func TestIsTrustedUntrustedCA(t *testing.T) {
	a, _ := newCA(t)
	if IsTrusted(context.Background(), a) {
		t.Fatal("a freshly created CA must not be trusted")
	}
}

func TestTrustCommandsReferenceCert(t *testing.T) {
	a, _ := newCA(t)
	for _, cmd := range TrustCommands(a) {
		if strings.Contains(strings.Join(cmd, " "), a.CertPath()) {
			return
		}
	}
	if len(TrustCommands(a)) > 0 {
		t.Fatal("trust commands do not reference the CA certificate")
	}
}
