package core

import (
	"strings"
	"testing"
)

func TestSystemPromptSkillsInventoryUsesSkillFormatter(t *testing.T) {
	skills := []Skill{{Name: "edit", Description: "Replace text", FilePath: "/skills/edit/SKILL.md"}}
	breakdown := SystemPromptBreakdownFor(BuildSystemPromptOptions{Skills: skills})
	want := strings.TrimSpace(FormatSkillsForPrompt(skills))
	for _, segment := range breakdown.Segments {
		if segment.Name == "skills-inventory" {
			if segment.Text != want {
				t.Fatalf("skills inventory = %q, want %q", segment.Text, want)
			}
			return
		}
	}
	t.Fatal("skills inventory segment missing")
}
