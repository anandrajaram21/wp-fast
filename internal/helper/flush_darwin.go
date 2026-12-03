//go:build darwin

package helper

import (
	"context"
	"os/exec"
	"time"
)

// flushDNS clears macOS resolver caches so hosts changes apply immediately. Errors are ignored.
func flushDNS() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "/usr/bin/dscacheutil", "-flushcache").Run()
	_ = exec.CommandContext(ctx, "/usr/bin/killall", "-HUP", "mDNSResponder").Run()
}
