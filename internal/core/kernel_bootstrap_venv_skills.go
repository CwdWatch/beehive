package core

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func fileContentHash(path string) string {
	b, e := os.ReadFile(path)
	if e != nil {
		return "unreadable"
	}
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}
func readTomlProjectSection(path string) (string, bool) {
	b, e := os.ReadFile(path)
	if e != nil {
		return "", false
	}
	lines := strings.Split(string(b), "\n")
	start := -1
	for i, l := range lines {
		if strings.TrimSpace(l) == "[project]" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return "", false
	}
	out := []string{}
	for _, l := range lines[start:] {
		trim := strings.TrimSpace(l)
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			break
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n"), true
}
func ReadPythonSkillProjectName(skill BootstrapPythonSkill) string {
	section, ok := readTomlProjectSection(skill.PyprojectPath)
	if ok {
		for _, line := range strings.Split(section, "\n") {
			key, raw, ok := strings.Cut(line, "=")
			if !ok || strings.TrimSpace(key) != "name" {
				continue
			}
			if name := strings.Trim(strings.TrimSpace(raw), "\"'"); name != "" {
				return name
			}
		}
	}
	return strings.ReplaceAll(skill.ImportName, "_", "-")
}
func normalizeProjectName(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, "_", "-"))
}
func parseDependencyPackageName(dependency string) (string, bool) {
	x := strings.TrimSpace(strings.SplitN(dependency, ";", 2)[0])
	i := 0
	for i < len(x) {
		c := x[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-' {
			i++
		} else {
			break
		}
	}
	if i == 0 {
		return "", false
	}
	return normalizeProjectName(x[:i]), true
}
func readPythonSkillDependencyNames(skill BootstrapPythonSkill) []string {
	section, ok := readTomlProjectSection(skill.PyprojectPath)
	if !ok {
		return nil
	}
	lines := strings.Split(section, "\n")
	inside := false
	out := []string{}
	for _, line := range lines {
		x := strings.TrimSpace(line)
		if inside {
			if strings.HasPrefix(x, "]") {
				break
			}
			for _, raw := range strings.Split(x, ",") {
				candidate := strings.Trim(strings.TrimSpace(raw), "\"'")
				if candidate != "" {
					if n, ok := parseDependencyPackageName(candidate); ok {
						out = append(out, n)
					}
				}
			}
		} else if strings.HasPrefix(x, "dependencies") && strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(x, "dependencies")), "=") {
			inside = true
		}
	}
	return out
}
func toBootstrapSkill(skill KernelPythonSkill) BootstrapPythonSkill {
	return BootstrapPythonSkill{ImportName: skill.ImportName, PackagePath: skill.PackagePath, PyprojectPath: skill.PyprojectPath, PyprojectHash: fileContentHash(skill.PyprojectPath)}
}
func NormalizePythonSkills(skills []KernelPythonSkill) []BootstrapPythonSkill {
	byKey := map[string]BootstrapPythonSkill{}
	var add func(BootstrapPythonSkill)
	add = func(skill BootstrapPythonSkill) {
		key := bootstrapSkillKey(skill)
		if _, ok := byKey[key]; ok {
			return
		}
		// Record this skill before following dependencies that may lead back to it.
		byKey[key] = skill
		for _, dep := range readPythonSkillDependencyNames(skill) {
			if sibling, ok := resolveSiblingPythonSkillDependency(skill, dep); ok {
				add(sibling)
			}
		}
	}
	for _, skill := range skills {
		add(toBootstrapSkill(skill))
	}
	out := make([]BootstrapPythonSkill, 0, len(byKey))
	for _, s := range byKey {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PackagePath != out[j].PackagePath {
			return out[i].PackagePath < out[j].PackagePath
		}
		return out[i].ImportName < out[j].ImportName
	})
	return out
}
func resolveSiblingPythonSkillDependency(skill BootstrapPythonSkill, dependencyName string) (BootstrapPythonSkill, bool) {
	siblings := filepath.Dir(skill.PackagePath)
	entries, e := os.ReadDir(siblings)
	if e != nil {
		return BootstrapPythonSkill{}, false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pkg := filepath.Join(siblings, entry.Name())
		project := filepath.Join(pkg, "pyproject.toml")
		if _, e := os.Stat(project); e != nil {
			continue
		}
		candidate := BootstrapPythonSkill{ImportName: strings.ReplaceAll(entry.Name(), "-", "_"), PackagePath: pkg, PyprojectPath: project, PyprojectHash: fileContentHash(project)}
		if normalizeProjectName(ReadPythonSkillProjectName(candidate)) == dependencyName {
			return candidate, true
		}
	}
	return BootstrapPythonSkill{}, false
}
func NormalizeProjectName(name string) string { return normalizeProjectName(name) }
