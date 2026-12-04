package core

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type PromptTemplate struct {
	Name         string     `json:"name"`
	Description  string     `json:"description"`
	ArgumentHint *string    `json:"argumentHint,omitempty"`
	Content      string     `json:"content"`
	SourceInfo   SourceInfo `json:"sourceInfo"`
	FilePath     string     `json:"filePath"`
}
type LoadPromptTemplatesOptions struct {
	Cwd             string
	AgentDir        string
	PromptPaths     []string
	IncludeDefaults bool
}

func ParseCommandArgs(s string) []string {
	var out []string
	var b strings.Builder
	var quote rune
	quoted := false
	for _, r := range s {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				b.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			quoted = true
			continue
		}
		if r == ' ' || r == '\n' || r == '\t' || r == '\r' {
			if b.Len() > 0 || quoted {
				out = append(out, b.String())
				b.Reset()
				quoted = false
			}
			continue
		}
		b.WriteRune(r)
	}
	if b.Len() > 0 || quoted {
		out = append(out, b.String())
	}
	return out
}
func SubstituteArgs(content string, args []string) string {
	all := strings.Join(args, " ")
	r := []rune(content)
	var b strings.Builder
	for i := 0; i < len(r); {
		if r[i] != '$' {
			b.WriteRune(r[i])
			i++
			continue
		}
		if i+1 == len(r) {
			b.WriteRune('$')
			break
		}
		if r[i+1] == '@' {
			b.WriteString(all)
			i += 2
			continue
		}
		if r[i+1] == '{' {
			j := i + 2
			for j < len(r) && r[j] != '}' {
				j++
			}
			if j < len(r) {
				v := string(r[i+2 : j])
				if strings.HasPrefix(v, "@:") {
					parts := strings.SplitN(strings.TrimPrefix(v, "@:"), ":", 2)
					start, _ := strconv.Atoi(parts[0])
					if start < 1 {
						start = 1
					}
					end := len(args)
					if len(parts) == 2 {
						if n, e := strconv.Atoi(parts[1]); e == nil && n >= 0 && start-1+n < end {
							end = start - 1 + n
						}
					}
					if start-1 < len(args) {
						b.WriteString(strings.Join(args[start-1:end], " "))
					}
					i = j + 1
					continue
				}
			}
			b.WriteRune('$')
			i++
			continue
		}
		if strings.HasPrefix(string(r[i:]), "$ARGUMENTS") {
			b.WriteString(all)
			i += 10
			continue
		}
		if r[i+1] >= '0' && r[i+1] <= '9' {
			j := i + 1
			for j < len(r) && r[j] >= '0' && r[j] <= '9' {
				j++
			}
			n, _ := strconv.Atoi(string(r[i+1 : j]))
			if n > 0 && n <= len(args) {
				b.WriteString(args[n-1])
			}
			i = j
			continue
		}
		b.WriteRune('$')
		i++
	}
	return b.String()
}
func loadPromptTemplate(file string, source SourceInfo) *PromptTemplate {
	raw, e := os.ReadFile(file)
	if e != nil {
		return nil
	}
	fm, body, e := ParseFrontmatter(string(raw))
	if e != nil {
		fm = map[string]any{}
		body = StripFrontmatter(string(raw))
	}
	name := strings.TrimSuffix(filepath.Base(file), ".md")
	desc, _ := fm["description"].(string)
	if desc == "" {
		for _, line := range strings.Split(body, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				r := []rune(line)
				if len(r) > 60 {
					desc = string(r[:60]) + "..."
				} else {
					desc = line
				}
				break
			}
		}
	}
	hint, ok := fm["argument-hint"].(string)
	var hp *string
	if ok {
		hp = &hint
	}
	return &PromptTemplate{Name: name, Description: desc, ArgumentHint: hp, Content: body, SourceInfo: source, FilePath: file}
}
func LoadPromptTemplates(o LoadPromptTemplatesOptions) []PromptTemplate {
	var out []PromptTemplate
	global := filepath.Join(o.AgentDir, "prompts")
	project := filepath.Join(o.Cwd, ConfigDirName, "prompts")
	source := func(path string) SourceInfo {
		scope := ScopeTemporary
		base := filepath.Dir(path)
		if under(path, global) {
			scope = ScopeUser
			base = global
		} else if under(path, project) {
			scope = ScopeProject
			base = project
		}
		return CreateSyntheticSourceInfo(path, "local", scope, &base)
	}
	addDir := func(dir string) {
		entries, e := os.ReadDir(dir)
		if e != nil {
			return
		}
		for _, en := range entries {
			path := filepath.Join(dir, en.Name())
			if !en.IsDir() && SkillMarkdownName(en.Name()) {
				if t := loadPromptTemplate(path, source(path)); t != nil {
					out = append(out, *t)
				}
			}
		}
	}
	if o.IncludeDefaults {
		addDir(global)
		addDir(project)
	}
	for _, raw := range o.PromptPaths {
		path := normalizeResourcePath(raw)
		if !filepath.IsAbs(path) {
			path = filepath.Join(o.Cwd, path)
		}
		st, e := os.Stat(path)
		if e != nil {
			continue
		}
		if st.IsDir() {
			addDir(path)
		} else if st.Mode().IsRegular() && strings.HasSuffix(path, ".md") {
			if t := loadPromptTemplate(path, source(path)); t != nil {
				out = append(out, *t)
			}
		}
	}
	return out
}
func ExpandPromptTemplate(text string, templates []PromptTemplate) string {
	name, args, ok := ParseSlashCommand(text)
	if !ok {
		return text
	}
	for _, t := range templates {
		if t.Name == name {
			return SubstituteArgs(t.Content, ParseCommandArgs(args))
		}
	}
	return text
}
func ParseSlashCommand(text string) (string, string, bool) {
	if !strings.HasPrefix(text, "/") {
		return "", "", false
	}
	v := strings.TrimPrefix(text, "/")
	i := strings.IndexAny(v, " \t\r\n")
	if i < 0 {
		return v, "", true
	}
	return v[:i], strings.TrimSpace(v[i:]), true
}
