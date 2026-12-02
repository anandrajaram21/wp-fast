// Package cli defines wpf's command-line interface. Commands are thin adapters over internal/app:
// they parse flags, call one App method, and render the result for humans or as JSON.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/buildinfo"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/output"
	"github.com/anandrajaram21/wp-fast/internal/privileged"
)

// env carries global flags and lazily-built dependencies to commands.
type env struct {
	json    bool
	quiet   bool
	site    string
	out     *output.Printer
	appInst *app.App
}

func (e *env) app() (*app.App, error) {
	if e.appInst != nil {
		return e.appInst, nil
	}
	a, err := app.New(app.Options{Logf: e.out.Progress, Interactive: interactive()})
	if err != nil {
		return nil, err
	}
	e.appInst = a
	return a, nil
}

// siteArg resolves the site selector: positional argument, then --site, then the working directory.
func (e *env) siteArg(args []string) string {
	if len(args) > 0 && args[0] != "" {
		return args[0]
	}
	return e.site
}

func interactive() bool {
	if os.Getenv("WPF_NONINTERACTIVE") != "" || os.Getenv("CI") != "" {
		return false
	}
	return privileged.IsTerminal(os.Stdin)
}

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	e := &env{}
	root := newRoot(e)
	cmd, err := root.ExecuteContextC(ctx)
	if err == nil {
		return 0
	}
	var exit *exitError
	if errors.As(err, &exit) {
		return exit.code
	}
	if e.out == nil {
		e.out = output.New(e.json, e.quiet)
	}
	if !isStructured(err) && isUsageError(err) && cmd != nil {
		err = errs.New(errs.Usage, "%s", err.Error()).WithHint("see `%s --help`", cmd.CommandPath())
	}
	e.out.Error(err)
	return errs.ExitCode(err)
}

// isUsageError recognizes cobra's argument and command validation errors.
func isUsageError(err error) bool {
	msg := err.Error()
	for _, p := range []string{"unknown command", "unknown flag", "unknown shorthand", "accepts ", "requires at least", "requires at most", "invalid argument", "flag needs"} {
		if strings.HasPrefix(msg, p) {
			return true
		}
	}
	return false
}

func isStructured(err error) bool {
	var e *errs.Error
	return errors.As(err, &e)
}

// exitError propagates a passthrough command's exit code without printing an error.
type exitError struct{ code int }

func (e *exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

func newRoot(e *env) *cobra.Command {
	root := &cobra.Command{
		Use:   "wpf",
		Short: "Fast local WordPress sites from the command line",
		Long: `wpf creates and runs local WordPress sites with native PHP, MySQL/MariaDB and
automatic HTTPS. No containers, no VMs.

Every command accepts --json for machine-readable output. Site commands take an
optional site (name, domain, id or path) and default to the site containing the
current directory.

Get started:
  wpf setup            one-time: trusted HTTPS + hosts access (asks for your password once)
  wpf create mysite    new site at ./mysite, served at https://mysite.local
  wpf login            open wp-admin without a password`,
		Version:       buildinfo.String(),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			if os.Getenv("WPF_JSON") == "1" {
				e.json = true
			}
			e.out = output.New(e.json, e.quiet)
		},
	}
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return errs.New(errs.Usage, "%s", err.Error()).WithHint("see `%s --help`", cmd.CommandPath())
	})
	pf := root.PersistentFlags()
	pf.BoolVar(&e.json, "json", false, "print machine-readable JSON to stdout (also WPF_JSON=1)")
	pf.BoolVarP(&e.quiet, "quiet", "q", false, "suppress progress output on stderr")
	pf.StringVarP(&e.site, "site", "s", "", "site name, domain, id or path (default: site containing the current directory)")

	root.AddGroup(
		&cobra.Group{ID: "sites", Title: "Sites:"},
		&cobra.Group{ID: "work", Title: "Working with a site:"},
		&cobra.Group{ID: "system", Title: "System:"},
	)
	add := func(group string, cmds ...*cobra.Command) {
		for _, c := range cmds {
			c.GroupID = group
			root.AddCommand(c)
		}
	}
	add("sites", createCmd(e), initCmd(e), importCmd(e), cloneCmd(e), exportCmd(e), listCmd(e), infoCmd(e),
		startCmd(e), stopCmd(e), restartCmd(e), deleteCmd(e), setCmd(e), blueprintCmd(e))
	add("work", openCmd(e), loginCmd(e), wpCmd(e), evalCmd(e), dbCmd(e), mailCmd(e), logsCmd(e), envCmd(e), shellCmd(e))
	add("system", setupCmd(e), doctorCmd(e), daemonCmd(e), configCmd(e), runtimeCmd(e), mcpCmd(e), agentCmd(e), schemaCmd(e), uninstallCmd(e), versionCmd(e))
	return root
}
