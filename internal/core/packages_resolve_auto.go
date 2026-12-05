package core

import (
	"os"
	"path/filepath"
)

func (m *PackageManager) addAutoDiscoveredPackageResources(a *ResourceAccumulator) {
	global, project := m.settings.global, m.settings.project
	globalBase := m.agentDir
	projectBase := filepath.Join(m.cwd, ConfigDirName)
	userMeta := PathMetadata{Source: AutoResourceSource, Scope: ScopeUser, Origin: TopLevelOrigin, BaseDir: globalBase}
	projectMeta := PathMetadata{Source: AutoResourceSource, Scope: ScopeProject, Origin: TopLevelOrigin, BaseDir: projectBase}
	add := func(typ ResourceType, paths []string, meta PathMetadata, overrides []string, base string) {
		for _, path := range paths {
			var disabled *DisabledBy
			if !isEnabledByOverrides(path, overrides, base) {
				reason := DisabledBySettings
				disabled = &reason
			}
			a.mapFor(typ).Add(path, meta, disabled)
		}
	}
	projectSkills := collectSkillEntries(filepath.Join(projectBase, "skills"), beehiveSkillDiscovery)
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	userAgents := filepath.Join(home, ".agents", "skills")
	for _, dir := range collectAncestorAgentsSkillDirs(m.cwd) {
		if filepath.Clean(dir) != filepath.Clean(userAgents) {
			projectSkills = append(projectSkills, collectSkillEntries(dir, agentsSkillDiscovery)...)
		}
	}
	add(SkillsResource, projectSkills, projectMeta, project.skills, projectBase)
	add(PromptsResource, collectAutoPromptEntries(filepath.Join(projectBase, "prompts")), projectMeta, project.prompts, projectBase)
	userSkills := collectSkillEntries(filepath.Join(globalBase, "skills"), beehiveSkillDiscovery)
	userSkills = append(userSkills, collectSkillEntries(userAgents, agentsSkillDiscovery)...)
	add(SkillsResource, userSkills, userMeta, global.skills, globalBase)
	if m.bundledSkillsDir != "" && m.EnableBuiltinSkills() {
		bundle := m.bundledSkillsDir
		builtinMeta := PathMetadata{Source: BuiltinResourceSource, Scope: ScopeUser, Origin: TopLevelOrigin, BaseDir: bundle}
		entries := collectSkillEntries(bundle, beehiveSkillDiscovery)
		if len(entries) == 0 {
			message := "built-in skills directory contains no skills; this build may be packaged incorrectly"
			if _, err := os.Stat(bundle); os.IsNotExist(err) {
				message = "built-in skills directory not found; this build may be packaged incorrectly"
			}
			a.Diagnostics = append(a.Diagnostics, WarningDiagnostic(message, &bundle))
		}
		websearchGate := []string(nil)
		if !m.BundledWebsearchEnabled() {
			websearchGate = []string{"-websearch/SKILL.md"}
		}
		for _, path := range entries {
			var disabled *DisabledBy
			if !isEnabledByOverrides(path, global.skills, bundle) {
				reason := DisabledBySettings
				disabled = &reason
			} else if !isEnabledByOverrides(path, websearchGate, bundle) {
				reason := DisabledByWebSearchOff
				disabled = &reason
			} else if !isEnabledByOverrides(path, m.extraBuiltinSkillOverrides, bundle) {
				reason := DisabledByMcpLogin
				disabled = &reason
			}
			a.mapFor(SkillsResource).Add(path, builtinMeta, disabled)
		}
	}
	add(PromptsResource, collectAutoPromptEntries(filepath.Join(globalBase, "prompts")), userMeta, global.prompts, globalBase)
}
