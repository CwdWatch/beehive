package core

import "fmt"

type SkillStateKind string

const (
	SkillActive               SkillStateKind = "active"
	SkillHidden               SkillStateKind = "hidden"
	SkillProjectCodeNotLoaded SkillStateKind = "projectCodeNotLoaded"
	SkillShadowed             SkillStateKind = "shadowed"
	SkillIgnoredForBundled    SkillStateKind = "ignoredForBundled"
	SkillDisabled             SkillStateKind = "disabled"
	SkillInvalid              SkillStateKind = "invalid"
)

type SkillState struct {
	Kind         SkillStateKind `json:"state"`
	WinnerPath   string         `json:"winnerPath,omitempty"`
	SettingsPath string         `json:"settingsPath,omitempty"`
	DisabledBy   string         `json:"by,omitempty"`
	Message      string         `json:"message,omitempty"`
}
type SkillStatus struct {
	Name string `json:"name"`
	Path string `json:"path"`
	SkillState
}

func (s SkillState) IsProblem() bool {
	return s.Kind == SkillShadowed || s.Kind == SkillIgnoredForBundled || s.Kind == SkillInvalid
}
func (s SkillStatus) Describe() string {
	switch s.Kind {
	case SkillActive:
		return "active"
	case SkillHidden:
		return fmt.Sprintf("hidden from the model (use /skill:%s)", s.Name)
	case SkillProjectCodeNotLoaded:
		return "active as markdown (project Python code is not loaded)"
	case SkillShadowed:
		return fmt.Sprintf("not loaded: %s has the same name and loads first", s.WinnerPath)
	case SkillIgnoredForBundled:
		return fmt.Sprintf(`not loaded: the bundled skill %q wins; to use this one instead, add "skills": ["-%s"] to %s`, s.Name, s.Name, s.SettingsPath)
	case SkillDisabled:
		switch s.DisabledBy {
		case "settings":
			return "disabled in settings"
		case "webSearchOff":
			return "disabled: web search is off (no key for the selected provider, or bundledSkills.websearch is false)"
		case "mcpLogin":
			return "disabled: its MCP integration is not logged in"
		}
	case SkillInvalid:
		return "invalid: " + s.Message
	}
	return "unknown"
}
