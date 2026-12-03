package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/output"
)

// mailSite picks the site filter: explicit site, else the site containing cwd, else all mail.
func mailSite(e *env, a *app.App, args []string, all bool) string {
	if all {
		return ""
	}
	if q := e.siteArg(args); q != "" {
		return q
	}
	if s, err := a.Site(""); err == nil {
		return s.ID
	}
	return ""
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
			msgs, err := a.MailList(cmd.Context(), mailSite(e, a, args, all), limit)
			if err != nil {
				return err
			}
			return e.out.Result(map[string]any{"messages": msgs}, func(w io.Writer) {
				if len(msgs) == 0 {
					fmt.Fprintln(w, "No mail.")
					return
				}
				rows := make([][]string, 0, len(msgs))
				for _, m := range msgs {
					to := ""
					if len(m.To) > 0 {
						to = m.To[0]
					}
					rows = append(rows, []string{m.ID, m.Date.Local().Format("Jan 02 15:04"), to, m.Subject})
				}
				output.Table(w, []string{"ID", "DATE", "TO", "SUBJECT"}, rows)
			})
		},
	}
	list.Flags().BoolVar(&all, "all", false, "show mail from every site")
	list.Flags().IntVarP(&limit, "limit", "n", 25, "number of messages")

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
			m, err := a.MailRead(cmd.Context(), e.site, id)
			if err != nil {
				return err
			}
			return e.out.Result(m, func(w io.Writer) {
				output.KV(w, [][2]string{{"From", m.From}, {"To", fmt.Sprint(m.To)}, {"Date", m.Date.Local().String()}, {"Subject", m.Subject}})
				fmt.Fprintln(w)
				fmt.Fprintln(w, m.Text)
			})
		},
	}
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
			if err := a.MailClear(cmd.Context(), mailSite(e, a, args, clearAll)); err != nil {
				return err
			}
			return e.out.Result(map[string]bool{"cleared": true}, func(w io.Writer) { fmt.Fprintln(w, "✓ cleared") })
		},
	}
	clear.Flags().BoolVar(&clearAll, "all", false, "delete mail from every site")
	cmd.AddCommand(list, read, clear)
	return cmd
}
