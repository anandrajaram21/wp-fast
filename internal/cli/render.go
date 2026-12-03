package cli

import (
	"fmt"
	"io"
	"os/exec"
	goruntime "runtime"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/output"
)

func renderSite(w io.Writer, s *app.SiteInfo) {
	status := s.Status
	if s.Error != "" {
		status += " (" + s.Error + ")"
	}
	host := s.Database.Host
	if host == "" {
		host = "127.0.0.1"
	}
	db := fmt.Sprintf("%s %s on %s:%d (user %s, password %s, database %s)", s.Database.Engine, s.Database.Version, host, s.Database.Port, s.Database.User, s.Database.Password, s.Database.Name)
	pairs := [][2]string{
		{"Name", s.Name},
		{"Status", status},
		{"URL", s.URL},
		{"Admin", s.AdminURL},
		{"Aliases", strings.Join(s.Aliases, ", ")},
		{"Path", s.Path},
		{"Web root", s.WebRoot},
		{"WordPress", s.WordPress},
		{"PHP", s.PHP},
		{"Database", db},
		{"Multisite", s.Multisite},
		{"Mail", s.MailURL},
	}
	if len(s.Logs) > 0 {
		pairs = append(pairs, [2]string{"Logs", tildePath(strings.TrimSuffix(s.Logs["php"], "/php-error.log"))})
	}
	output.KV(w, pairs)
}

func renderWarnings(o *output.Printer, warnings []string) {
	for _, w := range warnings {
		o.Warn("%s", w)
	}
}

func renderSummaries(w io.Writer, rows []app.SiteSummary) {
	if len(rows) == 0 {
		fmt.Fprintln(w, "No sites yet. Create one with `wpf create <name>`.")
		return
	}
	table := make([][]string, 0, len(rows))
	for _, r := range rows {
		table = append(table, []string{r.Name, r.Status, r.URL, r.PHP, r.DB, tildePath(r.Path)})
	}
	output.Table(w, []string{"NAME", "STATUS", "URL", "PHP", "DATABASE", "PATH"}, table)
}

func renderReport(w io.Writer, r *app.Report) {
	for _, s := range r.Steps {
		mark := "✓"
		if !s.OK {
			mark = "✗"
		}
		line := fmt.Sprintf("%s %-14s %s", mark, s.Name, s.Detail)
		fmt.Fprintln(w, strings.TrimRight(line, " "))
		if s.Fix != "" {
			fmt.Fprintf(w, "  %-14s fix: %s\n", "", s.Fix)
		}
	}
}

func openBrowser(url string) error {
	name := "xdg-open"
	if goruntime.GOOS == "darwin" {
		name = "open"
	}
	return exec.Command(name, url).Start()
}
