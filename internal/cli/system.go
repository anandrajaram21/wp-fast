package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/buildinfo"
	"github.com/anandrajaram21/wp-fast/internal/daemon"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/output"
	"github.com/anandrajaram21/wp-fast/internal/paths"
)

func setupCmd(e *env) *cobra.Command {
	o := app.SetupOptions{}
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "One-time setup: trusted HTTPS, hosts-file access, runtimes, daemon",
		Long: `One-time machine setup. Safe to re-run; it only does what is missing.

  1. Creates a local certificate authority and trusts it, so every site gets a
     valid HTTPS certificate automatically (no per-site steps, ever).
  2. Installs a tiny root-owned helper that may only edit wpf's block in
     /etc/hosts, so creating sites never asks for a password again.
  3. Downloads the default PHP, database, Mailpit, WP-CLI and WordPress.
  4. Starts the wpf daemon (router on ports 80 and 443).

Your administrator password is requested once for steps 1 and 2.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			r, err := a.Setup(cmd.Context(), o)
			if err != nil {
				return err
			}
			if err := e.out.Result(r, func(w io.Writer) {
				st := output.StyleFor(w)
				renderReport(w, r)
				if r.OK {
					fmt.Fprintf(w, "\n%s All set. Create a site with %s.\n", st.OK(), st.Code("wpf create <name>"))
				}
			}); err != nil {
				return err
			}
			if !r.OK {
				return &exitError{code: errs.ExitCode(errs.New(errs.SetupRequired, ""))}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&o.NoDownload, "no-download", false, "skip downloading default runtimes")
	cmd.Flags().BoolVar(&o.Autostart, "autostart", false, "also start the daemon (and your running sites) at login")
	return cmd
}

func uninstallCmd(e *env) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Undo setup: stop everything, remove CA trust, the hosts helper and hosts entries",
		Long:  "Undo `wpf setup`. Sites, runtimes and ~/.wpf are left in place; delete ~/.wpf yourself to remove everything.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := confirm("Stop all sites and remove wpf's system integration?", yes); err != nil {
				return err
			}
			a, err := e.app()
			if err != nil {
				return err
			}
			r, err := a.Uninstall(cmd.Context())
			if err != nil {
				return err
			}
			if err := e.out.Result(r, func(w io.Writer) { renderReport(w, r) }); err != nil {
				return err
			}
			if !r.OK {
				return &exitError{code: errs.ExitCode(errs.New(errs.SetupRequired, ""))}
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	return cmd
}

func doctorCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose HTTPS trust, hosts entries, ports, the daemon and every site",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			r := a.Doctor(cmd.Context())
			if err := e.out.Result(r, func(w io.Writer) { renderReport(w, r) }); err != nil {
				return err
			}
			if !r.OK {
				return &exitError{code: errs.ExitCode(errs.New(errs.SetupRequired, ""))}
			}
			return nil
		},
	}
}

func daemonCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Manage the background daemon (router + process supervisor)",
		Long:  "The daemon serves every site on ports 80/443 and supervises PHP, databases and Mailpit. It starts automatically when needed.",
	}
	run := &cobra.Command{
		Use:   "run",
		Short: "Run the daemon in the foreground",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := paths.Default()
			if err != nil {
				return err
			}
			return daemon.Run(cmd.Context(), p)
		},
	}
	status := &cobra.Command{
		Use:   "status",
		Short: "Show daemon status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			st, err := a.Daemon.Status(cmd.Context())
			if err != nil {
				return err
			}
			return e.out.Result(st, func(w io.Writer) {
				sty := output.StyleFor(w)
				output.Header(w, "wpfd", sty.Status("running"))
				output.KV(w, [][2]string{
					{"Version", st.Version},
					{"PID", fmt.Sprint(st.PID)},
					{"Started", sty.Dim(st.StartedAt.Local().Format("2006-01-02 15:04:05"))},
					{"Ports", fmt.Sprintf("http %d, https %d", st.HTTPPort, st.HTTPSPort)},
					{"Mailpit", sty.Status(st.Mailpit)},
				})
				if len(st.Sites) > 0 {
					fmt.Fprintln(w)
					rows := make([][]string, 0, len(st.Sites))
					for _, s := range st.Sites {
						rows = append(rows, []string{sty.Bold(s.Name), sty.Status(s.State), sty.Status(s.PHP), sty.Status(s.DB)})
					}
					output.Table(w, []string{"SITE", "STATE", "PHP", "DB"}, rows)
				}
			})
		},
	}
	start := &cobra.Command{
		Use:   "start",
		Short: "Start the daemon in the background",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			st, err := a.Daemon.Ensure(cmd.Context(), e.out.Progress)
			if err != nil {
				return err
			}
			return e.out.Result(st, func(w io.Writer) {
				sty := output.StyleFor(w)
				fmt.Fprintf(w, "%s daemon running %s\n", sty.OK(), sty.Dim(fmt.Sprintf("(pid %d)", st.PID)))
			})
		},
	}
	stop := &cobra.Command{
		Use:   "stop",
		Short: "Stop the daemon and all sites",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			wasRunning, err := a.DaemonStop(cmd.Context())
			if err != nil {
				return err
			}
			return e.out.Result(map[string]bool{"stopped": true, "was_running": wasRunning}, func(w io.Writer) {
				sty := output.StyleFor(w)
				if !wasRunning {
					fmt.Fprintln(w, sty.Dim("daemon is not running"))
					return
				}
				fmt.Fprintf(w, "%s daemon stopped\n", sty.OK())
			})
		},
	}
	restart := &cobra.Command{
		Use:   "restart",
		Short: "Restart the daemon; running sites are restored",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			st, err := a.DaemonRestart(cmd.Context())
			if err != nil {
				return err
			}
			return e.out.Result(st, func(w io.Writer) {
				sty := output.StyleFor(w)
				fmt.Fprintf(w, "%s daemon restarted %s\n", sty.OK(), sty.Dim(fmt.Sprintf("(pid %d)", st.PID)))
			})
		},
	}
	var off bool
	autostart := &cobra.Command{
		Use:   "autostart",
		Short: "Start the daemon (and previously running sites) at login; --off to disable",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			if off {
				if err := a.RemoveAutostart(cmd.Context()); err != nil {
					return err
				}
				return e.out.Result(map[string]bool{"autostart": false}, func(w io.Writer) {
					sty := output.StyleFor(w)
					fmt.Fprintf(w, "%s autostart disabled\n", sty.OK())
				})
			}
			path, err := a.InstallAutostart(cmd.Context())
			if err != nil {
				return err
			}
			return e.out.Result(map[string]any{"autostart": true, "file": path}, func(w io.Writer) {
				sty := output.StyleFor(w)
				fmt.Fprintf(w, "%s autostart enabled %s\n", sty.OK(), sty.Dim("("+tildePath(path)+")"))
			})
		},
	}
	autostart.Flags().BoolVar(&off, "off", false, "disable autostart")
	cmd.AddCommand(run, status, start, stop, restart, autostart)
	return cmd
}

func configCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Show or change global settings (~/.wpf/config.json)",
	}
	get := &cobra.Command{
		Use:   "get [key]",
		Short: "Show settings",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			m, err := a.ConfigMap()
			if err != nil {
				return err
			}
			if len(args) == 1 {
				v, ok := m[args[0]]
				if !ok {
					return errs.New(errs.InvalidInput, "unknown config key %q", args[0]).WithHint("keys: %s", strings.Join(a.ConfigKeys(), ", "))
				}
				return e.out.Result(map[string]any{args[0]: v}, func(w io.Writer) { fmt.Fprintln(w, v) })
			}
			return e.out.Result(m, func(w io.Writer) {
				pairs := make([][2]string, 0, len(a.ConfigKeys()))
				for _, k := range a.ConfigKeys() {
					pairs = append(pairs, [2]string{k, fmt.Sprint(m[k])})
				}
				output.KV(w, pairs)
			})
		},
	}
	set := &cobra.Command{
		Use:     "set <key> <value>",
		Short:   "Change a setting",
		Example: "  wpf config set default_php 8.3\n  wpf config set https_port 8443",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			m, err := a.ConfigSet(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			return e.out.Result(m, func(w io.Writer) {
				sty := output.StyleFor(w)
				fmt.Fprintf(w, "%s %s = %v\n", sty.OK(), sty.Bold(args[0]), m[args[0]])
			})
		},
	}
	cmd.AddCommand(get, set)
	return cmd
}

func runtimeCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runtime",
		Short: "Manage downloaded PHP, MySQL, MariaDB, Mailpit, WP-CLI and VIP mu-plugins versions",
	}
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List installed and available runtimes",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			res, err := a.RuntimesList()
			if err != nil {
				return err
			}
			return e.out.Result(res, func(w io.Writer) {
				sty := output.StyleFor(w)
				if len(res.Installed) == 0 {
					fmt.Fprintln(w, sty.Dim("No managed runtimes downloaded yet."))
				} else {
					rows := make([][]string, 0, len(res.Installed))
					for _, i := range res.Installed {
						rows = append(rows, []string{sty.Bold(string(i.Kind)), i.Version, sty.Dim(tildePath(i.Path))})
					}
					output.Table(w, []string{"KIND", "VERSION", "PATH"}, rows)
				}
				fmt.Fprintln(w)
				keys := make([]string, 0, len(res.Available))
				for k := range res.Available {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				pairs := make([][2]string, 0, len(keys))
				for _, k := range keys {
					pairs = append(pairs, [2]string{"available " + k, strings.Join(res.Available[k], ", ")})
				}
				output.KV(w, pairs)
			})
		},
	}
	install := &cobra.Command{
		Use:     "install <php|mysql|mariadb|mailpit|wp-cli|vip-mu-plugins> [version]",
		Short:   "Download a runtime ahead of time",
		Example: "  wpf runtime install php 8.3\n  wpf runtime install mysql 8.0\n  wpf runtime install vip-mu-plugins master",
		Args:    cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			version := ""
			if len(args) == 2 {
				version = args[1]
			}
			res, err := a.RuntimeInstall(cmd.Context(), args[0], version)
			if err != nil {
				return err
			}
			return e.out.Result(res, func(w io.Writer) {
				sty := output.StyleFor(w)
				fmt.Fprintf(w, "%s %s installed\n", sty.OK(), sty.Bold(args[0]))
			})
		},
	}
	var rmYes bool
	remove := &cobra.Command{
		Use:     "remove <kind> <version>",
		Aliases: []string{"rm"},
		Short:   "Delete a downloaded runtime",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := confirm(fmt.Sprintf("Delete downloaded runtime %s %s?", args[0], args[1]), rmYes); err != nil {
				return err
			}
			a, err := e.app()
			if err != nil {
				return err
			}
			if err := a.RuntimeRemove(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			return e.out.Result(map[string]string{"removed": args[0] + " " + args[1]}, func(w io.Writer) {
				sty := output.StyleFor(w)
				fmt.Fprintf(w, "%s removed %s %s\n", sty.OK(), sty.Bold(args[0]), args[1])
			})
		},
	}
	remove.Flags().BoolVarP(&rmYes, "yes", "y", false, "don't ask for confirmation")
	cmd.AddCommand(list, install, remove)
	return cmd
}

func agentCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Set up AI coding agents (skill, AGENTS.md, MCP config)",
	}
	var force bool
	install := &cobra.Command{
		Use:   "install [site]",
		Short: "Write AGENTS.md, CLAUDE.md, .mcp.json and the wpf skill into a site",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			res, err := a.InstallAgentFiles(e.siteArg(args), force)
			if err != nil {
				return err
			}
			return e.out.Result(res, func(w io.Writer) {
				sty := output.StyleFor(w)
				for _, f := range res.Written {
					fmt.Fprintf(w, "%s wrote %s\n", sty.OK(), sty.Bold(f))
				}
				for _, f := range res.Skipped {
					fmt.Fprintf(w, "%s kept existing %s\n", sty.Dim("•"), sty.Dim(f))
				}
			})
		},
	}
	install.Flags().BoolVar(&force, "force", false, "overwrite existing AGENTS.md, CLAUDE.md and .mcp.json")
	skill := &cobra.Command{
		Use:   "skill",
		Short: "Print the wpf agent skill (SKILL.md)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return e.out.Result(map[string]string{"skill": string(app.Skill())}, func(w io.Writer) {
				_, _ = w.Write(app.Skill())
			})
		},
	}
	cmd.AddCommand(install, skill)
	return cmd
}

func versionCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the wpf version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			v := buildinfo.String()
			return e.out.Result(map[string]string{"version": v}, func(w io.Writer) { fmt.Fprintln(w, v) })
		},
	}
}

// schemaCmd describes every command and flag as JSON so agents can discover the CLI.
func schemaCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Describe all commands, flags, exit codes and error codes as JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			type flag struct {
				Name      string `json:"name"`
				Shorthand string `json:"shorthand,omitempty"`
				Type      string `json:"type"`
				Default   string `json:"default,omitempty"`
				Usage     string `json:"usage"`
			}
			type command struct {
				Path               string   `json:"path"`
				Group              string   `json:"group,omitempty"`
				Usage              string   `json:"usage"`
				Short              string   `json:"short"`
				Long               string   `json:"long,omitempty"`
				Aliases            []string `json:"aliases,omitempty"`
				Example            string   `json:"example,omitempty"`
				DisableFlagParsing bool     `json:"disable_flag_parsing,omitempty"`
				Interactive        bool     `json:"interactive,omitempty"`
				Flags              []flag   `json:"flags,omitempty"`
			}
			interactiveCmds := map[string]bool{
				"wpf shell":      true,
				"wpf db shell":   true,
				"wpf daemon run": true,
				"wpf mcp":        true,
			}
			var cmds []command
			var walk func(c *cobra.Command, group string)
			walk = func(c *cobra.Command, group string) {
				if c.Hidden || c.Name() == "help" || c.Name() == "completion" {
					return
				}
				if c.GroupID != "" {
					group = c.GroupID
				}
				if c.Runnable() && c != cmd.Root() {
					p := c.CommandPath()
					cc := command{
						Path:               p,
						Group:              group,
						Usage:              c.UseLine(),
						Short:              c.Short,
						Long:               c.Long,
						Aliases:            c.Aliases,
						Example:            c.Example,
						DisableFlagParsing: c.DisableFlagParsing,
						Interactive:        interactiveCmds[p],
					}
					c.NonInheritedFlags().VisitAll(func(f *pflag.Flag) {
						if f.Hidden || f.Name == "help" {
							return
						}
						cc.Flags = append(cc.Flags, flag{Name: f.Name, Shorthand: f.Shorthand, Type: f.Value.Type(), Default: f.DefValue, Usage: f.Usage})
					})
					cmds = append(cmds, cc)
				}
				for _, sub := range c.Commands() {
					walk(sub, group)
				}
			}
			walk(cmd.Root(), "")
			var global []flag
			cmd.Root().PersistentFlags().VisitAll(func(f *pflag.Flag) {
				global = append(global, flag{Name: f.Name, Shorthand: f.Shorthand, Type: f.Value.Type(), Default: f.DefValue, Usage: f.Usage})
			})
			exitCodes := map[string]int{"success": 0}
			for code, n := range errs.ExitCodes() {
				exitCodes[string(code)] = n
			}
			return output.WriteJSON(e.out.Out, map[string]any{
				"version":      buildinfo.String(),
				"global_flags": global,
				"env_vars": map[string]string{
					"WPF_HOME":           "override wpf state directory (default ~/.wpf)",
					"WPF_HOSTS_FILE":     "manage this hosts file instead of /etc/hosts, never via the privileged helper (for sandboxes)",
					"WPF_JSON":           "set to 1 to force JSON output on all commands",
					"WPF_NONINTERACTIVE": "set to 1 to disable interactive prompts",
				},
				"commands":     cmds,
				"exit_codes":   exitCodes,
				"error_format": `{"error": {"code": "<code>", "message": "...", "hint": "..."}}`,
			})
		},
	}
}

func selfPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "wpf"
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		return r
	}
	return exe
}

func mcpCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run the MCP server (stdio) for AI agents",
		Long: `Run wpf as a Model Context Protocol server over stdio. Agents get tools for site
lifecycle, WP-CLI, PHP eval, SQL, search-replace, login links, captured mail
and logs.

Register it with Claude Code:   claude mcp add --scope user wpf -- wpf mcp
Other clients:                  wpf mcp config`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return serveMCP(cmd, e)
		},
	}
	cfg := &cobra.Command{
		Use:   "config",
		Short: "Print MCP client configuration for wpf",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			exe := selfPath()
			snippet := map[string]any{"mcpServers": map[string]any{"wpf": map[string]any{"command": exe, "args": []string{"mcp"}}}}
			return e.out.Result(snippet, func(w io.Writer) {
				sty := output.StyleFor(w)
				fmt.Fprintf(w, "%s\n  %s\n\n", sty.Bold("Claude Code:"), sty.Cyan("claude mcp add --scope user wpf -- "+exe+" mcp"))
				fmt.Fprintf(w, "%s\n  [mcp_servers.wpf]\n  command = %q\n  args = [\"mcp\"]\n\n", sty.Bold("Codex (~/.codex/config.toml):"), exe)
				fmt.Fprintln(w, sty.Bold("Cursor (~/.cursor/mcp.json), Claude Desktop and others:"))
				_ = output.WriteJSON(w, snippet)
			})
		},
	}
	install := &cobra.Command{
		Use:   "install",
		Short: "Register wpf with Claude Code (user scope)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			detail, err := a.InstallMCPClaude(cmd.Context())
			if err != nil {
				return err
			}
			return e.out.Result(map[string]any{"installed": true, "detail": detail}, func(w io.Writer) {
				sty := output.StyleFor(w)
				fmt.Fprintf(w, "%s wpf MCP server registered with Claude Code\n", sty.OK())
			})
		},
	}
	cmd.AddCommand(cfg, install)
	return cmd
}
