package core

import (
	"fmt"
	"strings"
)

const PythonSkillsUnavailableCustomType = "python_skills_unavailable"

// SkillsUnavailableNoticeContent formats the pre-turn warning for Python skills that failed to import.
func SkillsUnavailableNoticeContent(errors [][2]string) string {
	lines := []string{"[python-skills-unavailable]", "", "These installed Python skill modules failed to import into the Python kernel, so calling them raises an error:"}
	for _, item := range errors {
		lines = append(lines, fmt.Sprintf("- %s: %s", item[0], item[1]))
	}
	lines = append(lines, "", "Their shell command forms fail the same way. Fix the import error first (for example install the missing dependency with `uv pip install <pkg>` or reinstall the skill into the kernel venv), or use another approach.")
	return strings.Join(lines, "\n")
}
