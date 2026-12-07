package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

var ignoreFileNames = []string{".gitignore", ".ignore", ".fdignore"}

type skillDiscoveryMode uint8

const (
	beehiveSkillDiscovery skillDiscoveryMode = iota
	agentsSkillDiscovery
)

type ignoreRule struct {
	matcher                    *regexp.Regexp
	anchored, negated, dirOnly bool
}

type IgnoreMatcher struct{ rules []ignoreRule }

func newIgnoreMatcher() *IgnoreMatcher { return &IgnoreMatcher{} }
func (m *IgnoreMatcher) addRules(dir, root string) {
	rel := PathRelative(root, dir)
	prefix := ""
	if rel != "." && rel != "" {
		prefix = rel + "/"
	}
	for _, name := range ignoreFileNames {
		data, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil {
			continue
		}
		for _, line := range strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' || r == '\r' }) {
			if p, ok := prefixIgnorePattern(line, prefix); ok {
				m.addPattern(p)
			}
		}
	}
}
func (m *IgnoreMatcher) addPattern(line string) {
	neg := strings.HasPrefix(line, "!")
	if neg {
		line = line[1:]
	}
	dirOnly := strings.HasSuffix(line, "/")
	line = strings.TrimSuffix(line, "/")
	matcher, ok := ignoreGlobRegexp(line)
	var compiled *regexp.Regexp
	if ok {
		compiled = matcher
	}
	m.rules = append(m.rules, ignoreRule{compiled, strings.Contains(line, "/"), neg, dirOnly})
}
func ignoreGlobRegexp(pattern string) (*regexp.Regexp, bool) {
	var normalized strings.Builder
	for i := 0; i < len(pattern); i++ {
		if pattern[i] == '\\' && i+1 < len(pattern) {
			normalized.WriteString(pattern[i : i+2])
			i++
			continue
		}
		if pattern[i] == '*' && i+1 < len(pattern) && pattern[i+1] == '*' &&
			(i > 0 && pattern[i-1] != '/' || i+2 < len(pattern) && pattern[i+2] != '/') {
			normalized.WriteByte('*')
			i++
			continue
		}
		normalized.WriteByte(pattern[i])
	}
	pattern = normalized.String()
	var expression strings.Builder
	expression.WriteByte('^')
	for len(pattern) > 0 {
		i := strings.IndexByte(pattern, '\\')
		if i < 0 {
			i = len(pattern)
		}
		part, ok := globRegexp(pattern[:i])
		if !ok {
			return nil, false
		}
		expression.WriteString(strings.TrimSuffix(strings.TrimPrefix(part.String(), "^"), "$"))
		pattern = pattern[i:]
		if len(pattern) > 0 {
			if len(pattern) == 1 {
				return nil, false
			}
			_, width := utf8.DecodeRuneInString(pattern[1:])
			expression.WriteString(regexp.QuoteMeta(pattern[1 : 1+width]))
			pattern = pattern[1+width:]
		}
	}
	expression.WriteByte('$')
	compiled, err := regexp.Compile(expression.String())
	return compiled, err == nil
}
func (m *IgnoreMatcher) ignores(rel string, isDir bool) bool {
	p := strings.TrimSuffix(rel, "/")
	segments := strings.Split(p, "/")
	for i := len(m.rules) - 1; i >= 0; i-- {
		r := m.rules[i]
		if r.matcher == nil || r.dirOnly && !isDir {
			continue
		}
		matched := false
		if r.anchored {
			matched = r.matcher.MatchString(p)
		} else {
			for j := range segments {
				if r.matcher.MatchString(strings.Join(segments[j:], "/")) {
					matched = true
					break
				}
			}
		}
		if matched {
			return !r.negated
		}
	}
	return false
}
func prefixIgnorePattern(line, prefix string) (string, bool) {
	trim := strings.TrimSpace(line)
	if trim == "" || strings.HasPrefix(trim, "#") && !strings.HasPrefix(trim, `\#`) {
		return "", false
	}
	neg := false
	if strings.HasPrefix(line, "!") {
		neg = true
		line = line[1:]
	} else if strings.HasPrefix(line, `\!`) {
		line = line[1:]
	}
	line = strings.TrimPrefix(line, "/")
	p := prefix + line
	if neg {
		p = "!" + p
	}
	return p, true
}

type fileKind uint8

const markdownFile fileKind = iota

func extensionIs(name string, wanted []string) bool {
	ext := strings.TrimPrefix(filepath.Ext(name), ".")
	for _, v := range wanted {
		if ext == v {
			return true
		}
	}
	return false
}
func (kind fileKind) matches(name string) bool {
	return kind == markdownFile && extensionIs(name, []string{"md"})
}

type namedDirEntry struct{ name, path string }

func readEntriesSorted(dir string) []namedDirEntry {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil
	}
	out := make([]namedDirEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, namedDirEntry{entry.Name(), filepath.Join(dir, entry.Name())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}
func classifyPath(path string) (bool, bool) {
	info, e := os.Stat(path)
	if e != nil {
		return false, false
	}
	return info.IsDir(), info.Mode().IsRegular()
}
func collectFiles(dir string, kind fileKind) []string {
	m := newIgnoreMatcher()
	return collectFilesInner(dir, kind, true, m, dir)
}
func collectFilesInner(dir string, kind fileKind, skipNode bool, m *IgnoreMatcher, root string) []string {
	if _, e := os.Stat(dir); e != nil {
		return nil
	}
	m.addRules(dir, root)
	var files []string
	for _, entry := range readEntriesSorted(dir) {
		if strings.HasPrefix(entry.name, ".") || skipNode && entry.name == "node_modules" {
			continue
		}
		isDir, isFile := classifyPath(entry.path)
		rel := PathRelative(root, entry.path)
		if m.ignores(rel, isDir) {
			continue
		}
		if isDir {
			files = append(files, collectFilesInner(entry.path, kind, skipNode, m, root)...)
		} else if isFile && kind.matches(entry.name) {
			files = append(files, entry.path)
		}
	}
	return files
}
func collectSkillEntries(dir string, mode skillDiscoveryMode) []string {
	m := newIgnoreMatcher()
	return collectSkillEntriesInner(dir, mode, m, dir)
}
func collectSkillEntriesInner(dir string, mode skillDiscoveryMode, m *IgnoreMatcher, root string) []string {
	if _, e := os.Stat(dir); e != nil {
		return nil
	}
	m.addRules(dir, root)
	entries := readEntriesSorted(dir)
	for _, entry := range entries {
		if entry.name != "SKILL.md" {
			continue
		}
		isDir, isFile := classifyPath(entry.path)
		if !isDir && isFile && !m.ignores(PathRelative(root, entry.path), false) {
			return []string{entry.path}
		}
	}
	var found []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.name, ".") || entry.name == "node_modules" {
			continue
		}
		isDir, isFile := classifyPath(entry.path)
		rel := PathRelative(root, entry.path)
		if mode == beehiveSkillDiscovery && dir == root && !isDir && isFile && extensionIs(entry.name, []string{"md"}) && !m.ignores(rel, false) {
			found = append(found, entry.path)
			continue
		}
		if !isDir || m.ignores(rel, true) {
			continue
		}
		found = append(found, collectSkillEntriesInner(entry.path, mode, m, root)...)
	}
	return found
}
func collectAutoPromptEntries(dir string) []string { return collectTopLevelFiles(dir, markdownFile) }
func collectTopLevelFiles(dir string, kind fileKind) []string {
	if _, e := os.Stat(dir); e != nil {
		return nil
	}
	m := newIgnoreMatcher()
	m.addRules(dir, dir)
	var out []string
	for _, entry := range readEntriesSorted(dir) {
		if strings.HasPrefix(entry.name, ".") || entry.name == "node_modules" {
			continue
		}
		isDir, isFile := classifyPath(entry.path)
		if !m.ignores(PathRelative(dir, entry.path), isDir) && !isDir && isFile && kind.matches(entry.name) {
			out = append(out, entry.path)
		}
	}
	return out
}
func readBeehiveManifest(root string) *BeehiveManifest {
	p := filepath.Join(root, "package.json")
	data, e := os.ReadFile(p)
	if e != nil {
		return nil
	}
	var v map[string]json.RawMessage
	if json.Unmarshal(data, &v) != nil {
		return nil
	}
	raw, ok := v["beehive"]
	if !ok {
		raw, ok = v["pi"]
	}
	if !ok {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil
	}
	return &BeehiveManifest{Skills: stringArray(m["skills"]), Prompts: stringArray(m["prompts"])}
}
func stringArray(raw json.RawMessage) *[]string {
	var values []any
	if json.Unmarshal(raw, &values) != nil || values == nil {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, v := range values {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return &out
}
func collectResourceFiles(dir string, kind ResourceType) []string {
	if kind == SkillsResource {
		return collectSkillEntries(dir, beehiveSkillDiscovery)
	}
	return collectFiles(dir, markdownFile)
}
func findGitRepoRoot(start string) string {
	dir := start
	for {
		if _, e := os.Stat(filepath.Join(dir, ".git")); e == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
func collectAncestorAgentsSkillDirs(start string) []string {
	root := findGitRepoRoot(start)
	dir := start
	var out []string
	for {
		out = append(out, filepath.Join(dir, ".agents", "skills"))
		if dir == root {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return out
}
