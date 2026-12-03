package app

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/fsutil"
	"github.com/anandrajaram21/wp-fast/internal/site"
)

//go:embed assets/SKILL.md
var skillMarkdown []byte

// Skill returns the wpf agent skill (SKILL.md contents).
func Skill() []byte { return skillMarkdown }

const agentsTemplate = `# AGENTS.md

This is a local WordPress site managed by **wpf**.

- URL: %s (admin: %s/wp-admin/)
- WordPress files: ` + "`%s`" + `
- Run ` + "`wpf info --json`" + ` for status, versions, database credentials and log paths.
- Log in to wp-admin with ` + "`wpf login --json`" + ` (one-time URL). Run WP-CLI with ` + "`wpf wp <command>`" + `.
- Query the database with ` + "`wpf db query \"SQL\" --json`" + `. Read captured email with ` + "`wpf mail list --json`" + `.

See ` + "`.agents/skills/wpf/SKILL.md`" + ` for the full command reference. The ` + "`wpf`" + ` MCP server (` + "`wpf mcp`" + `) is registered in ` + "`.mcp.json`" + `.
`

const mcpJSON = `{
  "mcpServers": {
    "wpf": {
      "command": "wpf",
      "args": ["mcp"]
    }
  }
}
`

// AgentFilesResult lists the files written.
type AgentFilesResult struct {
	Written []string `json:"written"`
	Skipped []string `json:"skipped,omitempty"`
}

// InstallAgentFiles writes AGENTS.md, CLAUDE.md, the wpf skill and .mcp.json into a site.
// Existing user files are preserved unless force is true (the skill itself is always refreshed).
func (a *App) InstallAgentFiles(query string, force bool) (*AgentFilesResult, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	return a.agentFiles(s, force)
}

func (a *App) writeAgentFiles(s *site.Site) error {
	_, err := a.agentFiles(s, false)
	return err
}

// refreshManagedAgentsMD updates the URL line in AGENTS.md when a site's domain or HTTPS
// changes, without clobbering user customizations.
func (a *App) refreshManagedAgentsMD(s *site.Site, oldURL string) {
	p := filepath.Join(s.Path, "AGENTS.md")
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	src := string(b)
	oldLine := fmt.Sprintf("- URL: %s (admin: %s/wp-admin/)", oldURL, oldURL)
	newURL := a.URLs.Home(s)
	newLine := fmt.Sprintf("- URL: %s (admin: %s/wp-admin/)", newURL, newURL)
	if strings.Contains(src, oldLine) {
		_ = fsutil.WriteFileAtomic(p, []byte(strings.ReplaceAll(src, oldLine, newLine)), 0o644)
	}
}

func (a *App) agentFiles(s *site.Site, force bool) (*AgentFilesResult, error) {
	res := &AgentFilesResult{Written: []string{}}
	home := a.URLs.Home(s)
	files := []struct {
		rel     string
		content []byte
		force   bool
	}{
		{".agents/skills/wpf/SKILL.md", skillMarkdown, true},
		{"AGENTS.md", []byte(fmt.Sprintf(agentsTemplate, home, home, s.Manifest.WebRoot)), force},
		{"CLAUDE.md", []byte("@AGENTS.md\n"), force},
		{".mcp.json", []byte(mcpJSON), force},
	}
	for _, f := range files {
		p := filepath.Join(s.Path, filepath.FromSlash(f.rel))
		if fsutil.Exists(p) && !f.force {
			res.Skipped = append(res.Skipped, f.rel)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, errs.Wrap(err, errs.Internal, "create directory for %s", f.rel)
		}
		if err := fsutil.WriteFileAtomic(p, f.content, 0o644); err != nil {
			return nil, errs.Wrap(err, errs.Internal, "write %s", f.rel)
		}
		res.Written = append(res.Written, f.rel)
	}
	// Claude Code discovers skills under .claude/skills; link to the shared copy.
	link := filepath.Join(s.Path, ".claude", "skills", "wpf")
	if _, err := os.Lstat(link); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return nil, errs.Wrap(err, errs.Internal, "create .claude/skills directory")
		}
		if err := os.Symlink(filepath.Join("..", "..", ".agents", "skills", "wpf"), link); err != nil {
			return nil, errs.Wrap(err, errs.Internal, "symlink .claude/skills/wpf")
		}
		res.Written = append(res.Written, ".claude/skills/wpf")
	} else if err != nil {
		return nil, errs.Wrap(err, errs.Internal, "stat .claude/skills/wpf")
	} else {
		res.Skipped = append(res.Skipped, ".claude/skills/wpf")
	}
	return res, nil
}
