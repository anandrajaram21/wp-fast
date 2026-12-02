//go:build !darwin

package helper

// flushDNS is a no-op: other platforms read /etc/hosts on every lookup.
func flushDNS() {}
