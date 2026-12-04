package core

import (
	"os"
	"path/filepath"
	"strings"
)

type LoadSkillsFromDirResult struct {
	Skills      []Skill
	Diagnostics []ResourceDiagnostic
}

func scopeForSkillSource(s string) SourceScope {
	switch s {
	case "user":
		return ScopeUser
	case "project":
		return ScopeProject
	default:
		return ScopeTemporary
	}
}
func pythonImportName(name string) string { return strings.ReplaceAll(name, "-", "_") }
func validPythonImportName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
func loadSkillFromFile(file, source string) (*Skill, []ResourceDiagnostic) {
	var ds []ResourceDiagnostic
	raw, e := os.ReadFile(file)
	if e != nil {
		return nil, []ResourceDiagnostic{WarningDiagnostic(e.Error(), strPtr(file))}
	}
	fm, _, e := ParseFrontmatter(string(raw))
	if e != nil {
		return nil, []ResourceDiagnostic{WarningDiagnostic("invalid YAML frontmatter: "+e.Error(), strPtr(file))}
	}
	dir := filepath.Dir(file)
	parent := filepath.Base(dir)
	desc, _ := fm["description"].(string)
	for _, msg := range ValidateSkillDescription(desc) {
		ds = append(ds, WarningDiagnostic(msg, strPtr(file)))
	}
	name, _ := fm["name"].(string)
	if name == "" {
		name = parent
	}
	for _, msg := range ValidateSkillName(name, parent) {
		ds = append(ds, WarningDiagnostic(msg, strPtr(file)))
	}
	if strings.TrimSpace(desc) == "" {
		return nil, ds
	}
	var py *SkillPythonMetadata
	if filepath.Base(file) == "SKILL.md" {
		pp := filepath.Join(dir, "pyproject.toml")
		if _, e := os.Stat(pp); e == nil {
			imp := pythonImportName(name)
			if !validPythonImportName(imp) {
				ds = append(ds, WarningDiagnostic("python skill import name \""+imp+"\" is invalid", strPtr(pp)))
			} else {
				pkg := filepath.Join(dir, "src", imp, "__init__.py")
				if _, e := os.Stat(pkg); e != nil {
					ds = append(ds, WarningDiagnostic("python skill package src/"+imp+"/__init__.py not found", strPtr(pp)))
				} else {
					py = &SkillPythonMetadata{ImportName: imp, PackagePath: dir, PyprojectPath: pp}
				}
			}
		}
	}
	scope := scopeForSkillSource(source)
	base := dir
	skill := Skill{Name: name, Description: desc, FilePath: file, BaseDir: dir, SourceInfo: CreateSyntheticSourceInfo(file, source, scope, &base), DisableModelInvocation: fm["disable-model-invocation"] == true, Kind: SkillMarkdown, Python: py}
	if py != nil {
		skill.Kind = SkillPython
	}
	return &skill, ds
}
func LoadSkillFromFile(file, source string) (*Skill, []ResourceDiagnostic) {
	return loadSkillFromFile(file, source)
}
func LoadSkillsFromDir(dir, source string) LoadSkillsFromDirResult {
	var result LoadSkillsFromDirResult
	var walk func(string, bool)
	walk = func(current string, root bool) {
		entries, e := os.ReadDir(current)
		if e != nil {
			return
		}
		// A SKILL.md makes this directory a skill root and suppresses all
		// direct markdown files and recursive children, even if it is ignored.
		for _, entry := range entries {
			if entry.Name() != "SKILL.md" {
				continue
			}
			path := filepath.Join(current, entry.Name())
			st, err := os.Stat(path)
			if err == nil && st.Mode().IsRegular() && !ignored(path, dir) {
				s, d := loadSkillFromFile(path, source)
				if s != nil {
					result.Skills = append(result.Skills, *s)
				}
				result.Diagnostics = append(result.Diagnostics, d...)
			}
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" {
				continue
			}
			path := filepath.Join(current, name)
			if ignored(path, dir) {
				continue
			}
			if entry.IsDir() {
				walk(path, false)
				continue
			}
			if !root || !SkillMarkdownName(name) || !entry.Type().IsRegular() {
				continue
			}
			s, d := loadSkillFromFile(path, source)
			if s != nil {
				result.Skills = append(result.Skills, *s)
			}
			result.Diagnostics = append(result.Diagnostics, d...)
		}
	}
	if st, e := os.Stat(dir); e == nil && st.IsDir() {
		walk(dir, true)
	}
	return result
}
func ignored(path, root string) bool {
	rel, e := filepath.Rel(root, path)
	if e != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	for d := filepath.Dir(path); ; d = filepath.Dir(d) {
		for _, f := range []string{".gitignore", ".ignore", ".fdignore"} {
			b, e := os.ReadFile(filepath.Join(d, f))
			if e != nil {
				continue
			}
			for _, line := range strings.Split(string(b), "\n") {
				p := strings.TrimSpace(line)
				if p == "" || strings.HasPrefix(p, "#") {
					continue
				}
				neg := strings.HasPrefix(p, "!")
				p = strings.TrimPrefix(p, "!")
				p = strings.TrimPrefix(p, "/")
				candidate := filepath.ToSlash(strings.TrimPrefix(d+string(filepath.Separator), root+string(filepath.Separator)))
				if candidate != "." && candidate != "" {
					p = candidate + "/" + p
				}
				matched, _ := filepath.Match(p, rel)
				if matched && !neg {
					return true
				}
				if strings.HasSuffix(p, "/**") {
					matched = strings.HasPrefix(rel, strings.TrimSuffix(p, "**"))
					if matched && !neg {
						return true
					}
				}
			}
		}
		if d == root || filepath.Dir(d) == d {
			break
		}
	}
	return false
}
func strPtr(s string) *string { return &s }
