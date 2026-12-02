// Package buildinfo exposes version metadata injected at build time.
package buildinfo

import "runtime/debug"

// Version is set via -ldflags "-X .../internal/buildinfo.Version=...".
var Version = "dev"

// String returns the version, falling back to the module version when built with `go install`.
func String() string {
	if Version != "dev" {
		return Version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return Version
}
