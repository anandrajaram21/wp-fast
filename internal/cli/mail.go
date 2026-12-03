package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/output"
)

// mailSite resolves the site filter for mail commands.
// When requireTarget is true (mail clear), omitting --all outside a site directory is an error
// rather than silently targeting every site.
func mailSite(e *env, a *app.App, args []string, all, requireTarget bool) (string, error) {
	explicit := e.siteArg(args)
	if all && explicit != "" {
		return "", errs.New(errs.Usage, "cannot combine --all with a site argument or --site").
			WithHint("pass either a site name or --all, not both")
	}
	if all {
		return "", nil
	}
	if explicit != "" {
		return explicit, nil
	}
	s, err := a.Site("")
	if err == nil {
		return s.ID, nil
	}
	// Only fall back when cwd is simply not inside a site; surface corrupt manifests.
	if !errs.Is(err, errs.Usage) {
		return "", err
	}
	if requireTarget {
		return "", errs.New(errs.Usage, "no site given and current directory is not inside a site").
			WithHint("pass a site name, cd into a site directory, or pass --all to clear mail from every site")
	}
	return "", nil
}

func mailCmd(e *env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mail",
		Short: "Read email captured from your sites (nothing is ever really sent)",
	}
	var all bool
	var limit int
	list := &cobra.Command{
		Use:   "list [site]",
		Short: "List captured emails (default: the current site's, --all for every site)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			siteQuery, err := mailSite(e, a, args, all, false)
			if err != nil {
				return err
			}
			msgs, err := a.MailList(cmd.Context(), siteQuery, limit)
			if err != nil {
				return err
			}
			return e.out.Result(map[string]any{"messages": msgs}, func(w io.Writer) {
				st := output.StyleFor(w)
				if len(msgs) == 0 {
					fmt.Fprintln(w, st.Dim("No captured mail."))
					return
				}
				rows := make([][]string, 0, len(msgs))
				for _, m := range msgs {
					to := ""
					if len(m.To) > 0 {
						to = m.To[0]
					}
					rows = append(rows, []string{
						st.Dim(m.ID),
						st.Dim(m.Date.Local().Format("Jan 02 15:04")),
						to,
						st.Bold(m.Subject),
					})
				}
				output.Table(w, []string{"ID", "DATE", "TO", "SUBJECT"}, rows)
			})
		},
	}
	list.Flags().BoolVar(&all, "all", false, "show mail from every site")
	list.Flags().IntVarP(&limit, "limit", "n", 25, "number of messages")

	var readAll bool
	read := &cobra.Command{
		Use:   "read [id|latest]",
		Short: "Show an email's headers and text body",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			id := "latest"
			if len(args) == 1 {
				id = args[0]
			}
			siteQuery := ""
			if id == "latest" {
				siteQuery, err = mailSite(e, a, nil, readAll, false)
				if err != nil {
					return err
				}
			}
			m, err := a.MailRead(cmd.Context(), siteQuery, id)
			if err != nil {
				return err
			}
			return e.out.Result(m, func(w io.Writer) {
				st := output.StyleFor(w)
				output.KV(w, [][2]string{
					{"From", m.From},
					{"To", strings.Join(m.To, ", ")},
					{"Date", st.Dim(m.Date.Local().Format("2006-01-02 15:04:05 MST"))},
					{"Subject", st.Bold(m.Subject)},
				})
				if st.Color {
					fmt.Fprintln(w, st.Rule(48))
				} else {
					fmt.Fprintln(w)
				}
				if strings.TrimSpace(m.Text) != "" {
					fmt.Fprintln(w, m.Text)
				} else if m.HTML != "" {
					fmt.Fprintln(w, st.Dim("(HTML-only email; use --json to read the HTML body)"))
				}
			})
		},
	}
	read.Flags().BoolVar(&readAll, "all", false, "read latest across all sites")

	var clearAll bool
	clear := &cobra.Command{
		Use:   "clear [site]",
		Short: "Delete captured emails (the current site's, or --all)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := e.app()
			if err != nil {
				return err
			}
			siteQuery, err := mailSite(e, a, args, clearAll, true)
			if err != nil {
				return err
			}
			if err := a.MailClear(cmd.Context(), siteQuery); err != nil {
				return err
			}
			return e.out.Result(map[string]bool{"cleared": true}, func(w io.Writer) {
				st := output.StyleFor(w)
				fmt.Fprintf(w, "%s cleared\n", st.OK())
			})
		},
	}
	clear.Flags().BoolVar(&clearAll, "all", false, "delete mail from every site")
	cmd.AddCommand(list, read, clear)
	return cmd
}
