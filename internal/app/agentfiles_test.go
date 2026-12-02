package app

import (
	"bytes"
	"os"
	"testing"
)

// The Claude Code plugin ships a copy of the embedded skill; keep them identical.
func TestPluginSkillInSync(t *testing.T) {
	plugin, err := os.ReadFile("../../plugin/skills/wpf/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plugin, Skill()) {
		t.Fatal("plugin/skills/wpf/SKILL.md differs from internal/app/assets/SKILL.md; run `just sync-skill`")
	}
}
