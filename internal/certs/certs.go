// Package certs runs a local certificate authority so every site gets HTTPS automatically.
// The CA is trusted once (by `wpf setup`); leaf certificates are then minted on demand during
// the TLS handshake and cached in memory and on disk.
package certs

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/hosts"
	"github.com/anandrajaram21/wp-fast/internal/tld"
)

const (
	caCertFile   = "rootCA.pem"
	caKeyFile    = "rootCA-key.pem"
	caValidity   = 10 * 365 * 24 * time.Hour
	leafValidity = 800 * 24 * time.Hour // Apple caps locally trusted leaves at 825 days.
	renewBefore  = 30 * 24 * time.Hour
	maxCacheSize = 512
)

// Authority is a loaded local CA that issues leaf certificates.
type Authority struct {
	dir     string
	cert    *x509.Certificate
	certPEM []byte
	key     *ecdsa.PrivateKey

	mu       sync.Mutex
	cache    map[string]*tls.Certificate
	inflight map[string]*issueCall
}

type issueCall struct {
	done chan struct{}
	cert *tls.Certificate
	err  error
}

// LoadOrCreate loads the CA from dir, creating it first if missing.
func LoadOrCreate(dir string) (*Authority, bool, error) {
	a, err := Load(dir)
	if err == nil {
		return a, false, nil
	}
	if !errs.Is(err, errs.SetupRequired) {
		return nil, false, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("create CA dir: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	lock, err := fsutil.AcquireLock(ctx, filepath.Join(dir, ".ca.lock"))
	if err != nil {
		return nil, false, fmt.Errorf("lock local CA: %w", err)
	}
	defer lock.Release()
	if a, err := Load(dir); err == nil {
		return a, false, nil
	} else if !errs.Is(err, errs.SetupRequired) {
		return nil, false, err
	}
	if err := create(dir); err != nil {
		return nil, false, fmt.Errorf("create local CA: %w", err)
	}
	a, err = Load(dir)
	return a, err == nil, err
}

// Load loads an existing CA from dir. It returns errs.SetupRequired if none exists.
func Load(dir string) (*Authority, error) {
	certPEM, err := os.ReadFile(filepath.Join(dir, caCertFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errs.New(errs.SetupRequired, "local certificate authority not created").WithHint("run `wpf setup`")
	}
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(filepath.Join(dir, caKeyFile))
	if err != nil {
		return nil, fmt.Errorf("read CA key: %w", err)
	}
	cert, err := parseCert(certPEM)
	if err != nil {
		return nil, fmt.Errorf("parse CA certificate: %w", err)
	}
	key, err := parseKey(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse CA key: %w", err)
	}
	if !key.PublicKey.Equal(cert.PublicKey) {
		return nil, errors.New("CA key does not match CA certificate")
	}
	return &Authority{
		dir: dir, cert: cert, certPEM: certPEM, key: key,
		cache: map[string]*tls.Certificate{}, inflight: map[string]*issueCall{},
	}, nil
}

func create(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          randomSerial(),
		Subject:               pkix.Name{CommonName: caName(), Organization: []string{"wpf local development CA"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(caValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
		// Even if the CA key leaked, it could only vouch for reserved local domains.
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         tld.Allowed(),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	// Write the key first so a crash never leaves a cert without its key.
	if err := fsutil.WriteFileAtomic(filepath.Join(dir, caKeyFile), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(dir, caCertFile), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

func caName() string {
	name := "user"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "localhost"
	}
	return fmt.Sprintf("wpf local development CA (%s@%s)", name, host)
}

// CertPath is the path of the CA certificate PEM.
func (a *Authority) CertPath() string { return filepath.Join(a.dir, caCertFile) }

// Cert returns the CA certificate.
func (a *Authority) Cert() *x509.Certificate { return a.cert }

// PEM returns a copy of the CA certificate in PEM form.
func (a *Authority) PEM() []byte { return bytes.Clone(a.certPEM) }

// Fingerprint is the hex SHA-256 of the CA certificate.
func (a *Authority) Fingerprint() string {
	sum := sha256.Sum256(a.cert.Raw)
	return hex.EncodeToString(sum[:])
}

// Issue returns a certificate for host (and *.host), minting it if needed. Safe for
// concurrent use; concurrent callers for the same host share one issuance.
func (a *Authority) Issue(host string) (*tls.Certificate, error) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !hosts.ValidHostname(host) {
		return nil, errs.New(errs.InvalidInput, "cannot issue certificate for %q", host)
	}
	a.mu.Lock()
	if c, ok := a.cache[host]; ok && a.fresh(c.Leaf, host) {
		a.mu.Unlock()
		return c, nil
	}
	if call, ok := a.inflight[host]; ok {
		a.mu.Unlock()
		<-call.done
		return call.cert, call.err
	}
	call := &issueCall{done: make(chan struct{})}
	a.inflight[host] = call
	a.mu.Unlock()

	call.cert, call.err = a.loadOrMint(host)

	a.mu.Lock()
	delete(a.inflight, host)
	if call.err == nil {
		if len(a.cache) >= maxCacheSize {
			clear(a.cache)
		}
		a.cache[host] = call.cert
	}
	a.mu.Unlock()
	close(call.done)
	return call.cert, call.err
}

// fresh reports whether leaf is usable for host: signed by this CA, covers host, and not
// close to expiry.
func (a *Authority) fresh(leaf *x509.Certificate, host string) bool {
	if leaf == nil || time.Until(leaf.NotAfter) < renewBefore {
		return false
	}
	if leaf.CheckSignatureFrom(a.cert) != nil {
		return false
	}
	return leaf.VerifyHostname(host) == nil
}

func (a *Authority) leafPaths(host string) (string, string) {
	d := filepath.Join(a.dir, "certs")
	return filepath.Join(d, host+".pem"), filepath.Join(d, host+"-key.pem")
}

func (a *Authority) loadOrMint(host string) (*tls.Certificate, error) {
	certPath, keyPath := a.leafPaths(host)
	if c, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil && c.Leaf != nil && a.fresh(c.Leaf, host) {
		return &c, nil
	}
	certPEM, keyPEM, err := a.mint(host)
	if err != nil {
		return nil, fmt.Errorf("issue certificate for %s: %w", host, err)
	}
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	// Disk caching is best effort: the in-memory certificate is already valid.
	if err := fsutil.WriteFileAtomic(keyPath, keyPEM, 0o600); err == nil {
		_ = fsutil.WriteFileAtomic(certPath, certPEM, 0o644)
	}
	return &c, nil
}

func (a *Authority) mint(host string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: randomSerial(),
		Subject:      pkix.Name{CommonName: host, Organization: []string{"wpf development certificate"}},
		DNSNames:     []string{host, "*." + host},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(leafValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.cert, &key.PublicKey, a.key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), nil
}

// WriteBundle writes the system root CAs plus the local CA to path, for PHP's
// openssl.cafile / curl.cainfo so loopback HTTPS requests from WordPress verify.
func WriteBundle(a *Authority, path string) error {
	var b strings.Builder
	if roots := systemRoots(); len(roots) > 0 {
		b.Write(roots)
		if !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
	}
	b.WriteString("# wpf local development CA\n")
	b.Write(a.certPEM)
	return fsutil.WriteFileAtomic(path, []byte(b.String()), 0o644)
}

// IsTrusted reports whether the OS trust store accepts certificates issued by this CA.
// It verifies a throwaway leaf against the system roots (Go uses the platform verifier on
// macOS, so keychain trust settings are honored).
func IsTrusted(_ context.Context, a *Authority) bool {
	const probe = "wpf-trust-check.local"
	certPEM, _, err := a.mint(probe)
	if err != nil {
		return false
	}
	leaf, err := parseCert(certPEM)
	if err != nil {
		return false
	}
	_, err = leaf.Verify(x509.VerifyOptions{DNSName: probe})
	return err == nil
}

// NixOSInstructions explains how to trust the CA declaratively on NixOS, where the system
// trust store cannot be modified imperatively.
func NixOSInstructions(a *Authority) string {
	return fmt.Sprintf("Add the wpf CA to your NixOS configuration and rebuild:\n\n  security.pki.certificateFiles = [ %q ];\n", a.CertPath())
}

func parseCert(data []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("no CERTIFICATE PEM block")
	}
	return x509.ParseCertificate(block.Bytes)
}

func parseKey(data []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("no PEM block")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("CA key is not ECDSA")
	}
	return ec, nil
}

func randomSerial() *big.Int {
	// RFC 5280 requires a positive serial number (>= 1).
	limit := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 127), big.NewInt(1))
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return n.Add(n, big.NewInt(1))
}
