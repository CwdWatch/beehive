package core

import (
	"os"
	"path/filepath"
	"strings"
)

func (m *PackageManager) addAutoDiscoveredPackageResources(a *ResourceAccumulator) {
	global, project := m.settings.global, m.settings.project
	globalBase := m.agentDir
	projectBase := filepath.Join(m.cwd, ConfigDirName)
	add := func(typ ResourceType, paths []string, scope SourceScope, base string, source MetadataSource, overrides []string) {
		meta := PathMetadata{Source: source, Scope: scope, Origin: TopLevelOrigin, BaseDir: base}
		for _, p := range paths {
			var disabled *DisabledBy
			if !isEnabledByOverrides(p, overrides, base) {
				d := DisabledBySettings
				disabled = &d
			}
			a.mapFor(typ).Add(p, meta, disabled)
		}
	}
	for _, entry := range []struct {
		scope SourceScope
		base  string
		s     Settings
	}{{ScopeProject, projectBase, project}, {ScopeUser, globalBase, global}} {
		for _, typ := range []ResourceType{SkillsResource, PromptsResource} {
			dir := filepath.Join(entry.base, resourceTypeDirName(typ))
			var entries []string
			if typ == SkillsResource {
				entries = collectSkillEntries(dir, beehiveSkillDiscovery)
			} else {
				entries = collectAutoPromptEntries(dir)
			}
			var overrides []string
			if typ == SkillsResource {
				overrides = entry.s.skills
			} else {
				overrides = entry.s.prompts
			}
			add(typ, entries, entry.scope, entry.base, AutoResourceSource, overrides)
		}
	}
	home, _ := os.UserHomeDir()
	homeAgents := filepath.Join(home, ".agents", "skills")
	for _, dir := range collectAncestorAgentsSkillDirs(m.cwd) {
		if dir == homeAgents {
			continue
		}
		add(SkillsResource, collectSkillEntries(dir, agentsSkillDiscovery), ScopeProject, projectBase, AutoResourceSource, project.skills)
	}
	add(SkillsResource, collectSkillEntries(homeAgents, agentsSkillDiscovery), ScopeUser, globalBase, AutoResourceSource, global.skills)
	if m.bundledSkillsDir != "" && (global.enableBuiltinSkills == nil || *global.enableBuiltinSkills) {
		entries := collectSkillEntries(m.bundledSkillsDir, beehiveSkillDiscovery)
		if len(entries) == 0 {
			p := m.bundledSkillsDir
			a.Diagnostics = append(a.Diagnostics, WarningDiagnostic("built-in skills directory contains no skills; this build may be packaged incorrectly", &p))
		}
		overrides := append(append([]string{}, global.skills...), m.extraBuiltinSkillOverrides...)
		websearchOff := global.bundledSkills != nil && global.bundledSkills.Websearch != nil && !*global.bundledSkills.Websearch
		for _, p := range entries {
			var d *DisabledBy
			if !isEnabledByOverrides(p, global.skills, m.bundledSkillsDir) {
				v := DisabledBySettings
				d = &v
			} else if websearchOff && strings.Contains(filepath.ToSlash(p), "/websearch/SKILL.md") {
				v := DisabledByWebSearchOff
				d = &v
			} else if !isEnabledByOverrides(p, m.extraBuiltinSkillOverrides, m.bundledSkillsDir) {
				v := DisabledByMcpLogin
				d = &v
			}
			a.mapFor(SkillsResource).Add(p, PathMetadata{Source: BuiltinResourceSource, Scope: ScopeUser, Origin: TopLevelOrigin, BaseDir: m.bundledSkillsDir}, d)
		}
	}
}
