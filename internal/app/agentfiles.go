package app

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"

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
- Log in to wp-admin with ` + "`wpf login`" + ` (one-time URL). Run WP-CLI with ` + "`wpf wp <command>`" + `.
- Query the database with ` + "`wpf db query \"SQL\" --json`" + `. Read captured email with ` + "`wpf mail list`" + `.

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
// Existing user files are never overwritten (the skill itself is always refreshed).
func (a *App) InstallAgentFiles(query string) (*AgentFilesResult, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	return a.agentFiles(s)
}

func (a *App) writeAgentFiles(s *site.Site) error {
	_, err := a.agentFiles(s)
	return err
}

func (a *App) agentFiles(s *site.Site) (*AgentFilesResult, error) {
	res := &AgentFilesResult{}
	home := a.URLs.Home(s)
	files := []struct {
		rel     string
		content []byte
		force   bool
	}{
		{".agents/skills/wpf/SKILL.md", skillMarkdown, true},
		{"AGENTS.md", []byte(fmt.Sprintf(agentsTemplate, home, home, s.Manifest.WebRoot)), false},
		{"CLAUDE.md", []byte("@AGENTS.md\n"), false},
		{".mcp.json", []byte(mcpJSON), false},
	}
	for _, f := range files {
		p := filepath.Join(s.Path, filepath.FromSlash(f.rel))
		if fsutil.Exists(p) && !f.force {
			res.Skipped = append(res.Skipped, f.rel)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		if err := fsutil.WriteFileAtomic(p, f.content, 0o644); err != nil {
			return nil, err
		}
		res.Written = append(res.Written, f.rel)
	}
	// Claude Code discovers skills under .claude/skills; link to the shared copy.
	link := filepath.Join(s.Path, ".claude", "skills", "wpf")
	if _, err := os.Lstat(link); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return nil, err
		}
		if err := os.Symlink(filepath.Join("..", "..", ".agents", "skills", "wpf"), link); err != nil {
			return nil, err
		}
		res.Written = append(res.Written, ".claude/skills/wpf")
	}
	return res, nil
}
