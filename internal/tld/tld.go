// Package tld defines the top-level domains wpf may use for sites. They are all reserved for
// local or testing use (RFC 6761/6762 and ICANN's .internal), which bounds what the root-owned
// hosts helper may redirect and what the local CA may issue certificates for.
package tld

import (
	"slices"
	"strings"
)

var allowed = []string{"local", "test", "localhost", "internal", "example"}

// Allowed returns a copy of the permitted top-level domains.
func Allowed() []string { return slices.Clone(allowed) }

// IsAllowed reports whether t is a permitted top-level domain.
func IsAllowed(t string) bool {
	return slices.Contains(allowed, t)
}

// IsLocal reports whether host ends in a permitted top-level domain.
func IsLocal(host string) bool {
	i := strings.LastIndexByte(host, '.')
	return i > 0 && IsAllowed(host[i+1:])
}

// List renders the allowed TLDs for messages, e.g. ".local, .test, …".
func List() string { return "." + strings.Join(allowed, ", .") }
