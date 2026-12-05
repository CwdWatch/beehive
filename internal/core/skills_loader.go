package core

import (
	"os"
	"path/filepath"
	"strings"
)

type LoadSkillsOptions struct {
	Cwd             string
	AgentDir        string
	SkillPaths      []string
	IncludeDefaults bool
}
type LoadSkillsResult struct {
	Skills      []Skill
	Diagnostics []ResourceDiagnostic
}

func normalizeResourcePath(s string) string {
	s = strings.TrimSpace(s)
	if s == "~" {
		h, _ := os.UserHomeDir()
		return h
	}
	if strings.HasPrefix(s, "~/") {
		h, _ := os.UserHomeDir()
		return filepath.Join(h, s[2:])
	}
	if strings.HasPrefix(s, "~") {
		h, _ := os.UserHomeDir()
		return filepath.Join(h, s[1:])
	}
	return s
}
func CanonicalizePath(path string) string {
	p, e := filepath.EvalSymlinks(path)
	if e != nil {
		return path
	}
	return p
}
func LoadSkills(options LoadSkillsOptions) LoadSkillsResult {
	var out LoadSkillsResult
	var collisions, importWarnings []ResourceDiagnostic
	names := map[string]string{}
	paths := map[string]bool{}
	imports := map[string]string{}
	add := func(s Skill) {
		rp := CanonicalizePath(s.FilePath)
		if paths[rp] {
			return
		}
		if winner, ok := names[s.Name]; ok {
			c := ResourceCollision{ResourceType: "skill", Name: s.Name, WinnerPath: winner, LoserPath: s.FilePath}
			collisions = append(collisions, CollisionDiagnostic("name \""+s.Name+"\" collision", s.FilePath, c))
			return
		}
		paths[rp] = true
		names[s.Name] = s.FilePath
		if s.Python != nil {
			if n, ok := imports[s.Python.ImportName]; ok {
				importWarnings = append(importWarnings, WarningDiagnostic("python import name \""+s.Python.ImportName+"\" is shared by skills \""+n+"\" and \""+s.Name+"\"", strptr(s.FilePath)))
			} else {
				imports[s.Python.ImportName] = s.Name
			}
		}
		out.Skills = append(out.Skills, s)
	}
	user := filepath.Join(options.AgentDir, "skills")
	project := filepath.Join(options.Cwd, ConfigDirName, "skills")
	if options.IncludeDefaults {
		for _, item := range []struct{ dir, src string }{{user, "user"}, {project, "project"}} {
			r := LoadSkillsFromDir(item.dir, item.src)
			out.Diagnostics = append(out.Diagnostics, r.Diagnostics...)
			for _, s := range r.Skills {
				add(s)
			}
		}
	}
	for _, raw := range options.SkillPaths {
		resolved := normalizeResourcePath(raw)
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(options.Cwd, resolved)
		}
		st, e := os.Stat(resolved)
		if e != nil {
			out.Diagnostics = append(out.Diagnostics, WarningDiagnostic("skill path does not exist", strptr(resolved)))
			continue
		}
		src := "path"
		if !options.IncludeDefaults {
			if under(resolved, user) {
				src = "user"
			} else if under(resolved, project) {
				src = "project"
			}
		}
		if st.IsDir() {
			r := LoadSkillsFromDir(resolved, src)
			out.Diagnostics = append(out.Diagnostics, r.Diagnostics...)
			for _, s := range r.Skills {
				add(s)
			}
		} else if st.Mode().IsRegular() && filepath.Ext(resolved) == ".md" {
			s, d := loadSkillFromFile(resolved, src)
			if s != nil {
				out.Diagnostics = append(out.Diagnostics, d...)
				add(*s)
			} else {
				out.Diagnostics = append(out.Diagnostics, d...)
			}
		} else {
			out.Diagnostics = append(out.Diagnostics, WarningDiagnostic("skill path is not a markdown file", strptr(resolved)))
		}
	}
	out.Diagnostics = append(out.Diagnostics, collisions...)
	out.Diagnostics = append(out.Diagnostics, importWarnings...)
	return out
}
func under(target, root string) bool {
	t := CanonicalizePath(target)
	r := CanonicalizePath(root)
	rel, e := filepath.Rel(r, t)
	return e == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
