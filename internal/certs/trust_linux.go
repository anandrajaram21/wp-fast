//go:build linux

package certs

import (
	"os"
	"os/exec"
)

var bundleCandidates = []string{
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/etc/ssl/cert.pem",
}

func systemRoots() []byte {
	candidates := make([]string, 0, len(bundleCandidates)+2)
	if f := os.Getenv("SSL_CERT_FILE"); f != "" {
		candidates = append(candidates, f)
	}
	if f := os.Getenv("NIX_SSL_CERT_FILE"); f != "" {
		candidates = append(candidates, f)
	}
	candidates = append(candidates, bundleCandidates...)
	for _, p := range candidates {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return b
		}
	}
	return nil
}

type anchor struct {
	dir, file string
	update    []string
}

func anchorStore() (anchor, bool) {
	stores := []anchor{
		{"/usr/local/share/ca-certificates", "wpf-local-ca.crt", []string{"update-ca-certificates"}},
		{"/etc/pki/ca-trust/source/anchors", "wpf-local-ca.pem", []string{"update-ca-trust", "extract"}},
		{"/etc/ca-certificates/trust-source/anchors", "wpf-local-ca.crt", []string{"trust", "extract-compat"}},
	}
	for _, s := range stores {
		if _, err := exec.LookPath(s.update[0]); err == nil {
			if _, err := os.Stat(s.dir); err == nil {
				return s, true
			}
		}
	}
	return anchor{}, false
}

func isNixOS() bool {
	_, err := os.Stat("/etc/NIXOS")
	return err == nil
}

// TrustCommands returns the root commands that add the CA to the system trust store, or nil
// when it cannot be done imperatively (NixOS: see NixOSInstructions; unknown distributions).
func TrustCommands(a *Authority) [][]string {
	if isNixOS() {
		return nil
	}
	s, ok := anchorStore()
	if !ok {
		return nil
	}
	return [][]string{
		{"install", "-m", "0644", a.CertPath(), s.dir + "/" + s.file},
		s.update,
	}
}

// UntrustCommands returns the root commands that remove the CA from the system trust store.
func UntrustCommands(_ *Authority) [][]string {
	if isNixOS() {
		return nil
	}
	s, ok := anchorStore()
	if !ok {
		return nil
	}
	return [][]string{{"rm", "-f", s.dir + "/" + s.file}, s.update}
}
