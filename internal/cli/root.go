// Package cli defines wpf's command-line interface. Commands are thin adapters over internal/app:
// they parse flags, call one App method, and render the result for humans or as JSON.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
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
	return executeArgs(os.Args[1:], os.Stdout, os.Stderr)
}

func executeArgs(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	e := &env{
		json: os.Getenv("WPF_JSON") == "1",
	}
	root := newRoot(e)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	// Handle --version / -v cleanly so --json / WPF_JSON=1 is honored.
	root.Flags().BoolP("version", "v", false, "print the wpf version")
	origRunE := root.RunE
	root.RunE = func(cmd *cobra.Command, args []string) error {
		if v, _ := cmd.Flags().GetBool("version"); v {
			ver := buildinfo.String()
			return e.out.Result(map[string]string{"version": ver}, func(w io.Writer) {
				fmt.Fprintln(w, "wpf "+ver)
			})
		}
		if origRunE != nil {
			return origRunE(cmd, args)
		}
		if e.json {
			return subcommandRequired(cmd)
		}
		return cmd.Help()
	}

	// Command groups (wpf db, wpf config, ...) aren't runnable, so cobra would print help
	// text to stdout. With --json the caller needs a JSON error instead.
	wantJSON := e.json || argsWantJSON(args)
	if wantJSON {
		if c, rest, ferr := root.Find(args); ferr == nil && c != root && !c.Runnable() && !hasHelpFlag(rest) {
			out := &output.Printer{JSON: true, Out: stdout, Err: stderr}
			err := subcommandRequired(c)
			out.Error(err)
			return errs.ExitCode(err)
		}
	}

	cmd, err := root.ExecuteContextC(ctx)
	if err == nil {
		return 0
	}
	var exit *exitError
	if errors.As(err, &exit) {
		return exit.code
	}
	if e.out == nil {
		// Flag parsing failed before PersistentPreRun, so --json may not have been parsed
		// (e.g. `wpf list --bogus --json`); honor it from the raw arguments.
		e.out = &output.Printer{JSON: wantJSON, Quiet: e.quiet, Out: stdout, Err: stderr}
	}
	if !isStructured(err) && isUsageError(err) && cmd != nil {
		err = errs.New(errs.Usage, "%s", err.Error()).WithHint("see `%s --help`", cmd.CommandPath())
	}
	e.out.Error(err)
	return errs.ExitCode(err)
}

// argsWantJSON reports whether the raw arguments request JSON output. The last --json
// flag before "--" wins, matching how the flag itself would be parsed.
func argsWantJSON(args []string) bool {
	want := false
	for _, a := range args {
		if a == "--" {
			break
		}
		switch {
		case a == "--json":
			want = true
		case strings.HasPrefix(a, "--json="):
			if v, err := strconv.ParseBool(strings.TrimPrefix(a, "--json=")); err == nil {
				want = v
			}
		}
	}
	return want
}

func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

// subcommandRequired is the usage error for a command group invoked without a subcommand.
func subcommandRequired(c *cobra.Command) error {
	var names []string
	for _, sub := range c.Commands() {
		if sub.IsAvailableCommand() {
			names = append(names, sub.Name())
		}
	}
	return errs.New(errs.Usage, "%s needs a subcommand", c.CommandPath()).
		WithHint("one of: %s (see `%s --help` or `wpf schema --json`)", strings.Join(names, ", "), c.CommandPath())
}

// isUsageError recognizes cobra's argument and command validation errors.
func isUsageError(err error) bool {
	msg := err.Error()
	for _, p := range []string{
		"unknown command",
		"unknown flag",
		"unknown shorthand",
		"accepts ",
		"requires at least",
		"requires at most",
		"invalid argument",
		"flag needs",
		"required flag(s)",
		"if any flags in the group",
	} {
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
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			if os.Getenv("WPF_JSON") == "1" {
				e.json = true
			}
			e.out = &output.Printer{JSON: e.json, Quiet: e.quiet, Out: cmd.OutOrStdout(), Err: cmd.ErrOrStderr()}
		},
	}
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return errs.New(errs.Usage, "%s", err.Error()).WithHint("see `%s --help`", cmd.CommandPath())
	})
	pf := root.PersistentFlags()
	pf.BoolVar(&e.json, "json", e.json, "print machine-readable JSON to stdout (also WPF_JSON=1)")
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
	installHelp(root)
	return root
}
