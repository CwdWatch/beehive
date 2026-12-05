package core

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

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

func skillNameFromPath(path string) string {
	if filepath.Base(path) == "SKILL.md" {
		return filepath.Base(filepath.Dir(path))
	}
	return strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
}

func buildSkillStatuses(skills []Skill, demoted []string, diagnostics []ResourceDiagnostic, resolved []ResolvedResource, settingsPath string) []SkillStatus {
	statuses := make([]SkillStatus, 0, len(skills)+len(diagnostics)+len(resolved))
	demotedPaths := make(map[string]bool, len(demoted))
	loadedPaths := make(map[string]bool, len(skills))
	for _, path := range demoted {
		demotedPaths[path] = true
	}
	for _, skill := range skills {
		loadedPaths[skill.FilePath] = true
		state := SkillState{Kind: SkillActive}
		if demotedPaths[skill.FilePath] {
			state.Kind = SkillProjectCodeNotLoaded
		} else if skill.DisableModelInvocation {
			state.Kind = SkillHidden
		}
		statuses = append(statuses, SkillStatus{Name: skill.Name, Path: skill.FilePath, SkillState: state})
	}
	isBundled := func(path string) bool {
		for _, resource := range resolved {
			if resource.Metadata.Source.Kind == "builtin" && under(path, resource.Path) {
				return true
			}
		}
		return false
	}
	failed := make(map[string][]string)
	for i := range diagnostics {
		diagnostic := &diagnostics[i]
		if diagnostic.Type == "collision" && diagnostic.Collision != nil {
			collision := diagnostic.Collision
			state := SkillState{Kind: SkillShadowed, WinnerPath: collision.WinnerPath}
			if isBundled(collision.WinnerPath) {
				state = SkillState{Kind: SkillIgnoredForBundled, WinnerPath: collision.WinnerPath, SettingsPath: settingsPath}
			}
			status := SkillStatus{Name: collision.Name, Path: collision.LoserPath, SkillState: state}
			if state.Kind == SkillIgnoredForBundled {
				diagnostic.Message += ": " + status.Describe()
			}
			statuses = append(statuses, status)
			continue
		}
		if diagnostic.Path == nil || filepath.Ext(*diagnostic.Path) != ".md" || loadedPaths[*diagnostic.Path] {
			continue
		}
		if diagnostic.Type == "warning" || diagnostic.Type == "error" {
			failed[*diagnostic.Path] = append(failed[*diagnostic.Path], diagnostic.Message)
		}
	}
	for path, messages := range failed {
		statuses = append(statuses, SkillStatus{Name: skillNameFromPath(path), Path: path, SkillState: SkillState{Kind: SkillInvalid, Message: strings.Join(messages, "; ")}})
	}
	for _, resource := range resolved {
		if resource.DisabledBy != nil {
			statuses = append(statuses, SkillStatus{Name: skillNameFromPath(resource.Path), Path: resource.Path, SkillState: SkillState{Kind: SkillDisabled, DisabledBy: string(*resource.DisabledBy)}})
		}
	}
	sort.Slice(statuses, func(i, j int) bool {
		if statuses[i].Name != statuses[j].Name {
			return statuses[i].Name < statuses[j].Name
		}
		return statuses[i].Path < statuses[j].Path
	})
	return statuses
}
