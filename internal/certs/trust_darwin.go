//go:build darwin

package certs

import (
	"context"
	"crypto/sha1" //nolint:gosec // SHA-1 only names the keychain item, as `security -Z` requires.
	"encoding/hex"
	"os/exec"
	"strings"
	"time"
)

const systemKeychain = "/Library/Keychains/System.keychain"

func systemRoots() []byte {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "find-certificate", "-a", "-p",
		"/System/Library/Keychains/SystemRootCertificates.keychain").Output()
	if err != nil {
		return nil
	}
	return out
}

// TrustCommands returns the root commands that add the CA to the system trust store.
func TrustCommands(a *Authority) [][]string {
	return [][]string{{"/usr/bin/security", "add-trusted-cert", "-d", "-r", "trustRoot", "-k", systemKeychain, a.CertPath()}}
}

// UntrustCommands returns the root commands that remove the CA from the system trust store.
func UntrustCommands(a *Authority) [][]string {
	return [][]string{
		{"/usr/bin/security", "remove-trusted-cert", "-d", a.CertPath()},
		{"/usr/bin/security", "delete-certificate", "-Z", a.fingerprintSHA1(), systemKeychain},
	}
}

// fingerprintSHA1 is the uppercase hex SHA-1, as macOS `security -Z` expects.
func (a *Authority) fingerprintSHA1() string {
	sum := sha1.Sum(a.cert.Raw) //nolint:gosec // identifier only
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}
