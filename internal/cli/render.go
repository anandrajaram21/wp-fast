package cli

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/app"
	"github.com/anandrajaram21/wp-fast/internal/output"
)

func renderSite(w io.Writer, s *app.SiteInfo) {
	st := output.StyleFor(w)
	status := st.Status(s.Status)
	if s.Error != "" {
		status += " " + st.Red("("+s.Error+")")
	}
	host := s.Database.Host
	if host == "" {
		host = "127.0.0.1"
	}
	db := fmt.Sprintf("%s %s %s %s:%d %s %s (%s/%s)",
		s.Database.Engine, s.Database.Version,
		st.Dim("·"), host, s.Database.Port,
		st.Dim("·"), s.Database.Name, s.Database.User, s.Database.Password)

	output.Header(w, s.Name, status)
	pairs := [][2]string{
		{"URL", st.URL(s.URL)},
		{"Admin", st.URL(s.AdminURL)},
		{"Aliases", strings.Join(s.Aliases, ", ")},
		{"Path", st.Dim(tildePath(s.Path))},
		{"Web root", st.Dim(tildePath(s.WebRoot))},
		{"WordPress", s.WordPress},
		{"PHP", s.PHP},
		{"Database", db},
		{"Multisite", s.Multisite},
		{"Platform", platformLine(s)},
		{"Mail", st.URL(s.MailURL)},
	}
	if len(s.Logs) > 0 {
		pairs = append(pairs, [2]string{"Logs", st.Dim(tildePath(filepath.Dir(filepath.Dir(s.Logs["php"]))))})
	}
	output.KV(w, pairs)
}

func renderWarnings(o *output.Printer, warnings []string) {
	for _, w := range warnings {
		o.Warn("%s", w)
	}
}

func renderSummaries(w io.Writer, rows []app.SiteSummary) {
	st := output.StyleFor(w)
	if len(rows) == 0 {
		fmt.Fprintf(w, "%s Create one with %s.\n", st.Dim("No sites yet."), st.Code("wpf create <name>"))
		return
	}
	table := make([][]string, 0, len(rows))
	for _, r := range rows {
		table = append(table, []string{
			st.Bold(r.Name),
			st.Status(r.Status),
			st.URL(r.URL),
			r.PHP,
			r.DB,
			st.Dim(tildePath(r.Path)),
		})
	}
	output.Table(w, []string{"NAME", "STATUS", "URL", "PHP", "DATABASE", "PATH"}, table)
}

func renderReport(w io.Writer, r *app.Report) {
	st := output.StyleFor(w)
	failed := 0
	for _, s := range r.Steps {
		mark := st.OK()
		name := st.Bold(s.Name)
		detail := st.Dim(s.Detail)
		if !s.OK {
			failed++
			mark = st.Fail()
			name = st.BoldRed(s.Name)
			detail = st.Red(s.Detail)
		}
		pad := ""
		if n := 14 - len(s.Name); n > 0 {
			pad = strings.Repeat(" ", n)
		}
		line := fmt.Sprintf("%s %s%s %s", mark, name, pad, detail)
		fmt.Fprintln(w, strings.TrimRight(line, " "))
		if s.Fix != "" {
			fmt.Fprintf(w, "  %s %s %s\n", strings.Repeat(" ", 14), st.Cyan("→ fix:"), s.Fix)
		}
	}
	if len(r.Steps) > 0 && st.Color {
		fmt.Fprintln(w)
		if failed == 0 {
			fmt.Fprintf(w, "%s %s\n", st.OK(), st.Dim(fmt.Sprintf("All %d checks passed.", len(r.Steps))))
		} else {
			fmt.Fprintf(w, "%s %s\n", st.Fail(), st.Yellow(fmt.Sprintf("%d of %d check(s) need attention.", failed, len(r.Steps))))
		}
	}
}

func openBrowser(ctx context.Context, url string) error {
	name := "xdg-open"
	if goruntime.GOOS == "darwin" {
		name = "open"
	}
	return exec.CommandContext(ctx, name, url).Start()
}

// platformLine describes a VIP site's platform ("" for regular sites, so the row is hidden).
func platformLine(s *app.SiteInfo) string {
	if s.VIP == nil {
		return s.Platform
	}
	line := "WordPress VIP"
	if sha := s.VIP.MUPlugins; sha != "" {
		if len(sha) > 12 {
			sha = sha[:12]
		}
		line += " · mu-plugins " + sha
	}
	if s.VIP.Repo != "" {
		line += " · " + tildePath(s.VIP.Repo)
	}
	return line
}
