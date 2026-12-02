//go:build darwin

package helper

import "os/exec"

// flushDNS clears macOS resolver caches so hosts changes apply immediately. Errors are ignored.
func flushDNS() {
	_ = exec.Command("/usr/bin/dscacheutil", "-flushcache").Run()
	_ = exec.Command("/usr/bin/killall", "-HUP", "mDNSResponder").Run()
}
