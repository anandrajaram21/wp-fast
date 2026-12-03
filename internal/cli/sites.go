package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/output"
)

// createFlags are shared by create, init, import and clone.
type createFlags struct {
	opts      app.CreateOptions
	https     string
	blueprint string
}

func (f *createFlags) register(cmd *cobra.Command, full bool) {
	fl := cmd.Flags()
	fl.StringVar(&f.opts.Domain, "domain", "", "domain (default <name>.local)")
	fl.StringVar(&f.opts.PHP, "php", "", "PHP version: 8.1-8.5 or system (default from config)")
	fl.StringVar(&f.opts.Database, "db", "", "database: mysql:8.0|8.4|9.7, mariadb:<version>, or <engine>:system")
	fl.StringVar(&f.https, "https", "", "serve over HTTPS: on|off (default on)")
	fl.BoolVar(&f.opts.VIP, "vip", false, "make a WordPress VIP site (VIP platform mu-plugins and wp-config)")
	fl.StringVar(&f.opts.VIPRepo, "vip-repo", "", "link a VIP application repository's themes, plugins, client-mu-plugins, vip-config, ... into wp-content (implies --vip)")
	fl.StringVar(&f.opts.VIPMUPlugins, "vip-mu-plugins", "", "vip-go-mu-plugins-built branch, tag or commit to pin (default master; implies --vip)")
	if !full {
		return
	}
	fl.StringVar(&f.opts.Dir, "dir", "", "directory for the site (default ./<name>)")
	fl.StringVar(&f.opts.Title, "title", "", "site title (default: name)")
	fl.StringVar(&f.opts.AdminUser, "admin-user", "", "admin username (default admin)")
	fl.StringVar(&f.opts.AdminPassword, "admin-password", "", "admin password (default password)")
	fl.StringVar(&f.opts.AdminEmail, "admin-email", "", "admin email (default admin@example.com)")
	fl.StringVar(&f.opts.WordPress, "wp", "latest", "WordPress version")
	fl.StringVar(&f.opts.Multisite, "multisite", "", "create a multisite network: subdirectory|subdomain")
	fl.StringVar(&f.opts.TablePrefix, "table-prefix", "", "database table prefix (default wp_)")
	fl.StringVar(&f.opts.SQL, "sql", "", "import this .sql/.sql.gz dump instead of a fresh install")
	fl.BoolVar(&f.opts.NoStart, "no-start", false, "leave the site stopped after creating it")
	fl.BoolVar(&f.opts.NoAgentFiles, "no-agent-files", false, "don't write AGENTS.md, CLAUDE.md, .mcp.json and the wpf skill")
}

func (f *createFlags) options(cmd *cobra.Command) (app.CreateOptions, error) {
	h, err := boolFlag("https", f.https, cmd.Flags().Changed("https"))
	if err != nil {
		return f.opts, err
	}
	o := f.opts
	o.HTTPS = h
	return o, nil
}

func renderCreate(e *env, res *app.CreateResult) error {
	return e.out.Result(res, func(w io.Writer) {
		st := output.StyleFor(w)
		fmt.Fprintf(w, "%s %s ready %s\n\n", st.OK(), st.Bold(res.Site.Name), st.Dim(fmt.Sprintf("in %.1fs", float64(res.DurationMS)/1000)))
		renderSite(w, res.Site)
		if res.Admin != nil {
			fmt.Fprintf(w, "\n%s  %s / %s  %s  %s\n",
				st.Dim("Log in"),
				st.Bold(res.Admin.User), res.Admin.Password,
				st.Dim("·"),
				st.Code("wpf login "+res.Site.Name))
		}
	})
}

func createCmd(e *env) *cobra.Command {
	f := &createFlags{}
	cmd := &cobra.Command{
		Use:   "create <name|path>",
		Short: "Create a new WordPress site",
		Long: `Create a new WordPress site and start it.

The argument is a site name (created in ./<name>) or a path (the last path element
becomes the name). The site is served at https://<name>.local.`,
		Example: `  wpf create shop
  wpf create ~/code/client-site --php 8.3 --db mariadb:system
  wpf create blog --blueprint starter
  wpf create net --multisite subdirectory
  wpf create client --multisite subdirectory --vip-repo ~/code/client-vip-repo`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			o, err := f.options(cmd)
			if err != nil {
				return err
			}
			if strings.ContainsAny(args[0], "/") || strings.HasPrefix(args[0], "~") || args[0] == "." || args[0] == ".." {
				if o.Dir != "" {
					return errs.New(errs.Usage, "cannot pass both a path argument (%q) and --dir", args[0]).
						WithHint("pass a site name with --dir, or pass the path alone")
				}
				o.Dir = args[0]
			} else {
				o.Name = args[0]
			}
			var res *app.CreateResult
			if f.blueprint != "" {
				res, err = a.CreateFromBlueprint(cmd.Context(), f.blueprint, o)
			} else {
				res, err = a.Create(cmd.Context(), o)
			}
			if err != nil {
				return err
			}
			renderWarnings(e.out, res.Warnings)
			return renderCreate(e, res)
		},
	}
	f.register(cmd, true)
	cmd.Flags().StringVar(&f.blueprint, "blueprint", "", "create from a saved blueprint (see `wpf blueprint`)")
	return cmd
}

func initCmd(e *env) *cobra.Command {
	f := &createFlags{}
	var name string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Turn the current directory into a site",
		Long: `Turn the current directory into a site.

Works in an empty directory (fresh WordPress), in a directory that already
contains WordPress (at the root or in app/public — your files are kept and
wp-config.php is pointed at the local database), or in a cloned repository with
a wpf.json.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			o, err := f.options(cmd)
			if err != nil {
				return err
			}
			o.Name, o.Dir, o.Adopt = name, a.Cwd, true
			res, err := a.Create(cmd.Context(), o)
			if err != nil {
				return err
			}
			renderWarnings(e.out, res.Warnings)
			return renderCreate(e, res)
		},
	}
	f.register(cmd, true)
	_ = cmd.Flags().MarkHidden("dir")
	cmd.Flags().StringVar(&name, "name", "", "site name (default: directory name)")
	return cmd
}

func importCmd(e *env) *cobra.Command {
	f := &createFlags{}
	var name string
	cmd := &cobra.Command{
		Use:   "import <archive.zip|directory>",
		Short: "Create a site from an export, backup archive or WordPress folder",
		Long: `Create a site from a wpf export, a zip backup, or a folder containing WordPress.

The source may hold WordPress at its root or in app/public, plus an optional
.sql/.sql.gz dump (root, app/sql or sql/). URLs in the database are rewritten to
the new site's URL.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			o, err := f.options(cmd)
			if err != nil {
				return err
			}
			o.Name = name
			res, err := a.ImportSite(cmd.Context(), app.ImportOptions{Source: args[0], CreateOptions: o})
			if err != nil {
				return err
			}
			renderWarnings(e.out, res.Warnings)
			return renderCreate(e, res)
		},
	}
	f.register(cmd, false)
	cmd.Flags().StringVar(&name, "name", "", "site name (default: from the archive)")
	cmd.Flags().StringVar(&f.opts.Dir, "dir", "", "directory for the site (default ./<name>)")
	return cmd
}

func cloneCmd(e *env) *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:     "clone <site> <new-name>",
		Short:   "Duplicate a site (files and database) under a new name",
		Example: "  wpf clone shop shop-staging",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			res, err := a.CloneSite(cmd.Context(), args[0], app.CreateOptions{Name: args[1], Dir: dir})
			if err != nil {
				return err
			}
			renderWarnings(e.out, res.Warnings)
			return renderCreate(e, res)
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "directory for the clone (default: next to the original)")
	return cmd
}

func exportCmd(e *env) *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "export [site]",
		Short: "Export a site (files + database) to a zip archive",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			res, err := a.ExportSite(cmd.Context(), e.siteArg(args), out)
			if err != nil {
				return err
			}
			return e.out.Result(res, func(w io.Writer) {
				st := output.StyleFor(w)
				fmt.Fprintf(w, "%s exported to %s %s\n", st.OK(), st.Bold(res.File), st.Dim(fmt.Sprintf("(%.1f MB)", float64(res.Bytes)/1e6)))
			})
		},
	}
	cmd.Flags().StringVarP(&out, "output", "o", "", "archive path (default ./<name>-<timestamp>.zip)")
	return cmd
}

func listCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List sites",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			rows, err := a.List(cmd.Context())
			if err != nil {
				return err
			}
			return e.out.Result(map[string]any{"sites": rows}, func(w io.Writer) { renderSummaries(w, rows) })
		},
	}
}

func infoCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "info [site]",
		Short: "Show a site's URLs, status, versions, database credentials and log paths",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			info, err := a.Info(cmd.Context(), e.siteArg(args))
			if err != nil {
				return err
			}
			return e.out.Result(info, func(w io.Writer) { renderSite(w, info) })
		},
	}
}

func lifecycleCmd(e *env, use, short string, run func(a *app.App, cmd *cobra.Command, site string) (*app.Result, error)) *cobra.Command {
	return &cobra.Command{
		Use:   use + " [site]",
		Short: short,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			started := time.Now()
			res, err := run(a, cmd, e.siteArg(args))
			if err != nil {
				return err
			}
			renderWarnings(e.out, res.Warnings)
			return e.out.Result(res, func(w io.Writer) {
				st := output.StyleFor(w)
				ms := st.Dim(fmt.Sprintf("(%dms)", time.Since(started).Milliseconds()))
				if res.Site.Status == "stopped" {
					fmt.Fprintf(w, "%s %s %s %s\n", st.OK(), st.Bold(res.Site.Name), st.Dim(res.Site.Status), ms)
					return
				}
				fmt.Fprintf(w, "%s %s %s %s  %s\n", st.OK(), st.Bold(res.Site.Name), st.Green(res.Site.Status), ms, st.URL(res.Site.URL))
			})
		},
	}
}

func startCmd(e *env) *cobra.Command {
	return lifecycleCmd(e, "start", "Start a site", func(a *app.App, cmd *cobra.Command, s string) (*app.Result, error) {
		return a.Start(cmd.Context(), s)
	})
}

func restartCmd(e *env) *cobra.Command {
	return lifecycleCmd(e, "restart", "Restart a site", func(a *app.App, cmd *cobra.Command, s string) (*app.Result, error) {
		return a.Restart(cmd.Context(), s)
	})
}

func stopCmd(e *env) *cobra.Command {
	var all bool
	cmd := lifecycleCmd(e, "stop", "Stop a site (or --all)", func(a *app.App, cmd *cobra.Command, s string) (*app.Result, error) {
		return a.Stop(cmd.Context(), s)
	})
	run := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !all {
			return run(cmd, args)
		}
		if e.siteArg(args) != "" {
			return errs.New(errs.Usage, "cannot combine --all with a site argument or --site").
				WithHint("pass either a site name or --all, not both")
		}
		a, err := e.app()
		if err != nil {
			return err
		}
		rows, err := a.StopAll(cmd.Context())
		if err != nil {
			return err
		}
		return e.out.Result(map[string]any{"sites": rows}, func(w io.Writer) { renderSummaries(w, rows) })
	}
	cmd.Flags().BoolVar(&all, "all", false, "stop every site")
	return cmd
}

func deleteCmd(e *env) *cobra.Command {
	var keep, yes bool
	cmd := &cobra.Command{
		Use:     "delete [site]",
		Aliases: []string{"rm"},
		Short:   "Delete a site and its files",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			// Look up via Registry.Find so missing/corrupt sites can still be deleted.
			entry, err := a.Registry.Find(e.siteArg(args), a.Cwd)
			if err != nil {
				return err
			}
			q := fmt.Sprintf("Delete site %s and ALL files in %s?", entry.Name, entry.Path)
			if keep {
				q = fmt.Sprintf("Unregister site %s (files in %s are kept)?", entry.Name, entry.Path)
			}
			if err := confirm(q, yes); err != nil {
				return err
			}
			res, err := a.Delete(cmd.Context(), entry.ID, keep)
			if err != nil {
				return err
			}
			renderWarnings(e.out, res.Warnings)
			return e.out.Result(res, func(w io.Writer) {
				st := output.StyleFor(w)
				if res.FilesDeleted {
					fmt.Fprintf(w, "%s deleted %s %s\n", st.OK(), st.Bold(res.Name), st.Dim("("+tildePath(res.Path)+")"))
				} else {
					fmt.Fprintf(w, "%s unregistered %s %s\n", st.OK(), st.Bold(res.Name), st.Dim("(files kept in "+tildePath(res.Path)+")"))
				}
			})
		},
	}
	cmd.Flags().BoolVar(&keep, "keep-files", false, "unregister the site but keep its directory")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	return cmd
}

func setCmd(e *env) *cobra.Command {
	var php, domain, https, database, vip, vipRepo, vipMU string
	var aliases []string
	cmd := &cobra.Command{
		Use:   "set [site]",
		Short: "Change a site's PHP version, domain, HTTPS, database engine or VIP mode",
		Long: `Change a site's settings. URLs in the database are rewritten when the domain
or HTTPS setting changes; changing the database engine/version migrates the data
(the previous database files are kept as a backup in .wpf/).

--vip on turns the site into a WordPress VIP site: VIP's platform mu-plugins replace
wp-content/mu-plugins (an existing one is moved to mu-plugins.pre-vip), wp-config.php
gets VIP's local constants, and multisites get VIP's sunrise.php. --vip-repo links a
VIP repository's code into wp-content; wpf refuses if that would replace your files.
--vip-mu-plugins re-pins VIP's mu-plugins (e.g. master for the newest commit).
--vip off undoes all of it.`,
		Example: `  wpf set --php 8.3
  wpf set shop --domain shop.test
  wpf set shop --https off
  wpf set shop --db mariadb:system
  wpf set client --vip on --vip-repo ~/code/client-vip-repo
  wpf set client --vip-mu-plugins master
  wpf set client --vip off`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			o := app.SetOptions{}
			if cmd.Flags().Changed("php") {
				o.PHP = &php
			}
			if cmd.Flags().Changed("domain") {
				o.Domain = &domain
			}
			if cmd.Flags().Changed("db") {
				o.Database = &database
			}
			if cmd.Flags().Changed("alias") {
				o.Aliases = &aliases
			}
			if o.HTTPS, err = boolFlag("https", https, cmd.Flags().Changed("https")); err != nil {
				return err
			}
			if o.VIP, err = boolFlag("vip", vip, cmd.Flags().Changed("vip")); err != nil {
				return err
			}
			if cmd.Flags().Changed("vip-repo") {
				o.VIPRepo = &vipRepo
			}
			if cmd.Flags().Changed("vip-mu-plugins") {
				o.VIPMUPlugins = &vipMU
			}
			res, err := a.Set(cmd.Context(), e.siteArg(args), o)
			if err != nil {
				return err
			}
			renderWarnings(e.out, res.Warnings)
			return e.out.Result(res, func(w io.Writer) { renderSite(w, res.Site) })
		},
	}
	cmd.Flags().StringVar(&php, "php", "", "PHP version (8.1-8.5 or system)")
	cmd.Flags().StringVar(&domain, "domain", "", "new domain")
	cmd.Flags().StringVar(&https, "https", "", "on|off")
	cmd.Flags().StringVar(&database, "db", "", "database engine:version (migrates data)")
	cmd.Flags().StringSliceVar(&aliases, "alias", nil, "extra domains that serve this site (repeatable)")
	cmd.Flags().StringVar(&vip, "vip", "", "WordPress VIP mode: on|off")
	cmd.Flags().StringVar(&vipRepo, "vip-repo", "", "link this VIP application repository into wp-content (implies --vip on)")
	cmd.Flags().StringVar(&vipMU, "vip-mu-plugins", "", "re-pin VIP's mu-plugins to a branch, tag or commit, e.g. master (implies --vip on)")
	return cmd
}

func blueprintCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "blueprint",
		Short: "Save sites as reusable templates",
		Long:  "Blueprints are saved sites (files + database). Create new sites from them with `wpf create <name> --blueprint <blueprint>`.",
	}
	var bpYes bool
	bpDel := &cobra.Command{
		Use:     "delete <name>",
		Aliases: []string{"rm"},
		Short:   "Delete a blueprint",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := confirm(fmt.Sprintf("Delete blueprint %q?", args[0]), bpYes); err != nil {
				return err
			}
			a, err := e.app()
			if err != nil {
				return err
			}
			if err := a.DeleteBlueprint(args[0]); err != nil {
				return err
			}
			return e.out.Result(map[string]any{"deleted": args[0]}, func(w io.Writer) {
				st := output.StyleFor(w)
				fmt.Fprintf(w, "%s deleted blueprint %s\n", st.OK(), st.Bold(args[0]))
			})
		},
	}
	bpDel.Flags().BoolVarP(&bpYes, "yes", "y", false, "don't ask for confirmation")
	bpList := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List blueprints",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			bps, err := a.Blueprints()
			if err != nil {
				return err
			}
			return e.out.Result(map[string]any{"blueprints": bps}, func(w io.Writer) {
				st := output.StyleFor(w)
				if len(bps) == 0 {
					fmt.Fprintf(w, "%s Save one with %s.\n", st.Dim("No blueprints yet."), st.Code("wpf blueprint save <site> <name>"))
					return
				}
				rows := make([][]string, 0, len(bps))
				for _, b := range bps {
					rows = append(rows, []string{
						st.Bold(b.Name),
						fmt.Sprintf("%.1f MB", float64(b.Bytes)/1e6),
						st.Dim(b.Created.Local().Format("2006-01-02 15:04")),
					})
				}
				output.Table(w, []string{"NAME", "SIZE", "CREATED"}, rows)
			})
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "save <site> <name>",
		Short: "Save a site as a blueprint",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			bp, err := a.SaveBlueprint(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			return e.out.Result(bp, func(w io.Writer) {
				st := output.StyleFor(w)
				fmt.Fprintf(w, "%s saved blueprint %s\n", st.OK(), st.Bold(bp.Name))
			})
		},
	}, bpList, bpDel)
	return cmd
}
