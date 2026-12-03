package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/output"
	"github.com/anandrajaram21/wp-fast/internal/privileged"
)

func stdio() app.IO { return app.IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr} }

func openCmd(e *env) *cobra.Command {
	var admin, mail, print bool
	cmd := &cobra.Command{
		Use:   "open [site]",
		Short: "Open a site in the browser (--admin logs you in automatically)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if admin && mail {
				return errs.New(errs.Usage, "cannot combine --admin and --mail").WithHint("pass either --admin or --mail")
			}
			a, err := e.app()
			if err != nil {
				return err
			}
			var url string
			switch {
			case mail:
				if _, err := a.Daemon.Ensure(cmd.Context(), a.Logf); err != nil {
					return err
				}
				url = a.MailURL()
			case admin:
				l, err := a.Login(cmd.Context(), e.siteArg(args), "", "")
				if err != nil {
					return err
				}
				url = l.URL
			default:
				res, err := a.Start(cmd.Context(), e.siteArg(args))
				if err != nil {
					return err
				}
				renderWarnings(e.out, res.Warnings)
				url = res.Site.URL
			}
			if !print && !e.json {
				if err := openBrowser(cmd.Context(), url); err != nil {
					return errs.Wrap(err, errs.ProcessFailed, "open browser")
				}
			}
			return e.out.Result(map[string]string{"url": url}, func(w io.Writer) { fmt.Fprintln(w, url) })
		},
	}
	cmd.Flags().BoolVar(&admin, "admin", false, "open wp-admin, logged in as the first administrator")
	cmd.Flags().BoolVar(&mail, "mail", false, "open the captured-mail inbox")
	cmd.Flags().BoolVar(&print, "print", false, "print the URL instead of opening it")
	return cmd
}

func loginCmd(e *env) *cobra.Command {
	var user, redirect string
	var open bool
	cmd := &cobra.Command{
		Use:   "login [site]",
		Short: "Create a one-time wp-admin login link (no password needed)",
		Long: `Create a one-time login URL, valid for 5 minutes, that signs the browser in.
Defaults to the first administrator. Ideal for agents driving a browser.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			res, err := a.Login(cmd.Context(), e.siteArg(args), user, redirect)
			if err != nil {
				return err
			}
			if open && !e.json {
				if err := openBrowser(cmd.Context(), res.URL); err != nil {
					return errs.Wrap(err, errs.ProcessFailed, "open browser")
				}
			}
			return e.out.Result(res, func(w io.Writer) { fmt.Fprintln(w, res.URL) })
		},
	}
	cmd.Flags().StringVarP(&user, "user", "u", "", "login, email or id of the user (default: first administrator)")
	cmd.Flags().StringVar(&redirect, "redirect", "", "where to go after login (default wp-admin), e.g. /wp-admin/plugins.php")
	cmd.Flags().BoolVar(&open, "open", false, "open the link in the browser")
	return cmd
}

// splitSiteFlag extracts leading wpf global flags (--site/-s, --json, --quiet/-q) from passthrough args.
func splitSiteFlag(e *env, args []string) ([]string, error) {
	for len(args) > 0 {
		a := args[0]
		switch {
		case a == "--site" || a == "-s":
			if len(args) < 2 {
				return nil, errs.New(errs.Usage, "flag needs an argument: %s", a).WithHint("pass a site name after %s", a)
			}
			e.site, args = args[1], args[2:]
		case strings.HasPrefix(a, "--site="):
			e.site, args = strings.TrimPrefix(a, "--site="), args[1:]
		case strings.HasPrefix(a, "-s="):
			e.site, args = strings.TrimPrefix(a, "-s="), args[1:]
		case a == "--json":
			e.json, args = true, args[1:]
			if e.out != nil {
				e.out.JSON = true
			}
		case strings.HasPrefix(a, "--json="):
			v, err := strconv.ParseBool(strings.TrimPrefix(a, "--json="))
			if err != nil {
				return nil, errs.New(errs.Usage, "invalid argument for --json: %s", a)
			}
			e.json, args = v, args[1:]
			if e.out != nil {
				e.out.JSON = v
			}
		case a == "--quiet" || a == "-q":
			e.quiet, args = true, args[1:]
			if e.out != nil {
				e.out.Quiet = true
			}
		case strings.HasPrefix(a, "--quiet="):
			v, err := strconv.ParseBool(strings.TrimPrefix(a, "--quiet="))
			if err != nil {
				return nil, errs.New(errs.Usage, "invalid argument for --quiet: %s", a)
			}
			e.quiet, args = v, args[1:]
			if e.out != nil {
				e.out.Quiet = v
			}
		case a == "--":
			return args[1:], nil
		default:
			return args, nil
		}
	}
	return args, nil
}

func wpCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "wp [--site <site>] <wp-cli args...>",
		Short: "Run WP-CLI against a site",
		Long: `Run any WP-CLI command against a site, using the site's PHP version and database.
wpf flags (--site, --json, --quiet) must come before the WP-CLI command. With --json the
output is captured and returned as {exit_code, stdout, stderr}.`,
		Example: `  wpf wp plugin list
  wpf wp --site shop user create bob bob@example.com --role=editor
  wpf wp --json option get blogname`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			args, err := splitSiteFlag(e, args)
			if err != nil {
				return err
			}
			if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
				return cmd.Help()
			}
			a, err := e.app()
			if err != nil {
				return err
			}
			if e.json {
				res, err := a.WPCapture(cmd.Context(), e.site, args)
				if err != nil {
					return err
				}
				if err := output.WriteJSON(e.out.Out, res); err != nil {
					return err
				}
				if res.ExitCode != 0 {
					return &exitError{code: res.ExitCode}
				}
				return nil
			}
			code, err := a.WP(cmd.Context(), e.site, args, stdio())
			if err != nil {
				return err
			}
			if code != 0 {
				return &exitError{code: code}
			}
			return nil
		},
	}
}

func evalCmd(e *env) *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "eval [code]",
		Short: "Run PHP code inside WordPress (code from argument, --file, or stdin)",
		Example: `  wpf eval 'echo home_url();'
  echo '<?php print_r(wp_get_themes());' | wpf eval`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && file != "" {
				return errs.New(errs.Usage, "cannot specify both inline code and --file").WithHint("pass either a code argument or --file")
			}
			a, err := e.app()
			if err != nil {
				return err
			}
			var code string
			switch {
			case len(args) == 1 && args[0] != "-":
				code = args[0]
			case file != "":
				b, err := os.ReadFile(file)
				if err != nil {
					return errs.Wrap(err, errs.NotFound, "read %s", file)
				}
				code = string(b)
			default:
				if len(args) == 0 && privileged.IsTerminal(os.Stdin) {
					return errs.New(errs.Usage, "no PHP code given").WithHint("pass PHP code as an argument, with --file, or pipe via stdin")
				}
				b, err := io.ReadAll(os.Stdin)
				if err != nil {
					return errs.Wrap(err, errs.Internal, "read stdin")
				}
				code = string(b)
			}
			if strings.TrimSpace(code) == "" {
				return errs.New(errs.Usage, "no PHP code given").WithHint("pass PHP code as an argument, with --file, or pipe via stdin")
			}
			res, err := a.EvalPHP(cmd.Context(), e.site, code)
			if err != nil {
				return err
			}
			if err := e.out.Result(res, func(w io.Writer) {
				fmt.Fprint(w, res.Stdout)
				fmt.Fprint(e.out.Err, res.Stderr)
			}); err != nil {
				return err
			}
			if res.ExitCode != 0 {
				return &exitError{code: res.ExitCode}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "PHP file to run")
	return cmd
}

func logsCmd(e *env) *cobra.Command {
	var services []string
	var lines int
	var follow bool
	cmd := &cobra.Command{
		Use:   "logs [site]",
		Short: "Show site logs (php, fpm, mysql, access, web)",
		Example: `  wpf logs --service php -n 50
  wpf logs -f`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if follow && e.json {
				return errs.New(errs.Usage, "--follow cannot be combined with --json").
					WithHint("omit --follow for a JSON snapshot, or omit --json to stream")
			}
			a, err := e.app()
			if err != nil {
				return err
			}
			if follow {
				return a.FollowLogs(cmd.Context(), e.siteArg(args), services, e.out.Out)
			}
			logs, err := a.Logs(e.siteArg(args), services, lines)
			if err != nil {
				return err
			}
			return e.out.Result(map[string]any{"logs": logs}, func(w io.Writer) {
				order := services
				if len(order) == 0 {
					order = app.LogServices()
				}
				for _, s := range order {
					if len(order) > 1 {
						fmt.Fprintf(w, "==> %s <==\n", s)
					}
					if logs[s] != "" {
						fmt.Fprintln(w, logs[s])
					}
				}
			})
		},
	}
	cmd.Flags().StringSliceVar(&services, "service", nil, "log to show: "+strings.Join(app.LogServices(), ", ")+" (repeatable; default all)")
	cmd.Flags().IntVarP(&lines, "lines", "n", 50, "number of lines")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "stream new lines")
	return cmd
}

func envCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "env [site]",
		Short: "Print shell exports that put the site's wp, php and mysql on PATH",
		Long:  "Print shell exports for a site. Use with eval: eval \"$(wpf env)\"",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			env, err := a.Env(cmd.Context(), e.siteArg(args))
			if err != nil {
				return err
			}
			return e.out.Result(env, func(w io.Writer) { fmt.Fprint(w, app.ExportLines(env)) })
		},
	}
}

func shellCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "shell [site]",
		Short: "Open a shell with the site's wp, php and mysql on PATH",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if e.json {
				return errs.New(errs.Usage, "shell is interactive and cannot be used with --json").
					WithHint("use `wpf env --json`, `wpf wp --json`, or `wpf eval --json`")
			}
			if !interactive() {
				return errs.New(errs.Usage, "shell requires a terminal").
					WithHint("use `wpf env`, `wpf wp`, or `wpf eval`")
			}
			a, err := e.app()
			if err != nil {
				return err
			}
			s, err := a.Site(e.siteArg(args))
			if err != nil {
				return err
			}
			env, err := a.Env(cmd.Context(), s.ID)
			if err != nil {
				return err
			}
			sh := os.Getenv("SHELL")
			if sh == "" {
				sh = "/bin/sh"
			}
			c := exec.CommandContext(cmd.Context(), sh) //nolint:gosec // G702: intentionally launches user's interactive $SHELL
			c.Dir = s.WebRoot()
			c.Env = os.Environ()
			for k, v := range env {
				c.Env = append(c.Env, k+"="+v)
			}
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			e.out.Progress("shell for %s (wp, php, mysql on PATH) — exit to return", s.Name)
			if err := c.Run(); err != nil {
				if c.ProcessState != nil {
					return &exitError{code: c.ProcessState.ExitCode()}
				}
				return errs.Wrap(err, errs.ProcessFailed, "run shell %s", sh)
			}
			return nil
		},
	}
}
