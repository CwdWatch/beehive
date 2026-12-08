package core

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

func fileContentHash(path string) string {
	b, e := os.ReadFile(path)
	if e != nil {
		return "unreadable"
	}
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

type pythonSkillProject struct {
	Name         string   `toml:"name"`
	Dependencies []string `toml:"dependencies"`
}

func readPythonSkillProject(path string) pythonSkillProject {
	data, err := os.ReadFile(path)
	if err != nil {
		return pythonSkillProject{}
	}
	var manifest struct {
		Project pythonSkillProject `toml:"project"`
	}
	if err := toml.Unmarshal(data, &manifest); err != nil {
		return pythonSkillProject{}
	}
	return manifest.Project
}

func ReadPythonSkillProjectName(skill BootstrapPythonSkill) string {
	if name := strings.TrimSpace(readPythonSkillProject(skill.PyprojectPath).Name); name != "" {
		return name
	}
	return strings.ReplaceAll(skill.ImportName, "_", "-")
}
func normalizeProjectName(name string) string {
	var result strings.Builder
	separator := false
	for _, r := range strings.ToLower(name) {
		if r == '-' || r == '_' || r == '.' {
			if !separator {
				result.WriteByte('-')
			}
			separator = true
		} else {
			result.WriteRune(r)
			separator = false
		}
	}
	return result.String()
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
	var names []string
	for _, dependency := range readPythonSkillProject(skill.PyprojectPath).Dependencies {
		if name, ok := parseDependencyPackageName(dependency); ok {
			names = append(names, name)
		}
	}
	return names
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
