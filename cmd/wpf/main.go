// Command wpf creates and runs local WordPress sites. See `wpf --help`.
package main

import (
	"os"
	"path/filepath"

	"github.com/anandrajaram21/wp-fast/internal/cli"
	"github.com/anandrajaram21/wp-fast/internal/helper"
)

func main() {
	// The root-owned privileged helper is a copy of this binary; when invoked under that
	// name it only performs its narrow job and never exposes the rest of the CLI.
	if filepath.Base(os.Args[0]) == "wpf-helper" {
		os.Exit(helper.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(cli.Execute())
}
