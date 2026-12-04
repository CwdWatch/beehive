package core

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

func isPattern(entry string) bool {
	return strings.HasPrefix(entry, "!") || strings.HasPrefix(entry, "+") || strings.HasPrefix(entry, "-") || strings.ContainsAny(entry, "*?")
}
func isOverridePattern(entry string) bool {
	return strings.HasPrefix(entry, "!") || strings.HasPrefix(entry, "+") || strings.HasPrefix(entry, "-")
}
func hasGlobPattern(entry string) bool { return strings.ContainsAny(entry, "*?") }
func splitPatterns(entries []string) (plain, patterns []string) {
	for _, e := range entries {
		if isPattern(e) {
			patterns = append(patterns, e)
		} else {
			plain = append(plain, e)
		}
	}
	return
}
func overridePatterns(patterns []string) []string {
	out := []string{}
	for _, p := range patterns {
		if isOverridePattern(p) {
			out = append(out, p)
		}
	}
	return out
}
func toPosix(s string) string { return strings.ReplaceAll(s, "\\", "/") }

func globRegexp(pattern string) (*regexp.Regexp, bool) {
	pattern = toPosix(pattern)
	var b strings.Builder
	b.WriteByte('^')
	for i := 0; i < len(pattern); {
		switch pattern[i] {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				i += 2
				if i < len(pattern) && pattern[i] == '/' {
					b.WriteString("(?:.*/)?")
					i++
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
				i++
			}
		case '?':
			b.WriteString("[^/]")
			i++
		case '[':
			j := strings.IndexByte(pattern[i+1:], ']')
			if j < 0 {
				return nil, false
			}
			j += i + 1
			cls := pattern[i+1 : j]
			if strings.HasPrefix(cls, "!") {
				cls = "^" + cls[1:]
			}
			b.WriteByte('[')
			b.WriteString(cls)
			b.WriteByte(']')
			i = j + 1
		default:
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
			i++
		}
	}
	b.WriteByte('$')
	r, e := regexp.Compile(b.String())
	return r, e == nil
}
func minimatch(value, pattern string) bool {
	r, ok := globRegexp(pattern)
	return ok && r.MatchString(toPosix(value))
}

type matchCandidates struct {
	rel, name, full                   string
	parentRel, parentName, parentFull *string
}

func candidatesFor(path, base string) matchCandidates {
	name := filepath.Base(path)
	if name == "." {
		name = ""
	}
	c := matchCandidates{rel: PathRelative(base, path), name: name, full: toPosix(path)}
	if name == "SKILL.md" {
		parent := filepath.Dir(path)
		pr := PathRelative(base, parent)
		pn := filepath.Base(parent)
		pf := toPosix(parent)
		c.parentRel = &pr
		c.parentName = &pn
		c.parentFull = &pf
	}
	return c
}
func matchesAnyPattern(path string, patterns []string, base string) bool {
	c := candidatesFor(path, base)
	for _, p := range patterns {
		p = toPosix(p)
		if minimatch(c.rel, p) || minimatch(c.name, p) || minimatch(c.full, p) || c.parentRel != nil && (minimatch(*c.parentRel, p) || minimatch(*c.parentName, p) || minimatch(*c.parentFull, p)) {
			return true
		}
	}
	return false
}
func normalizeExactPattern(p string) string {
	if strings.HasPrefix(p, "./") {
		p = p[2:]
	} else if strings.HasPrefix(p, "."+string(filepath.Separator)) {
		p = p[2:]
	}
	return toPosix(p)
}
func matchesAnyExactPattern(path string, patterns []string, base string) bool {
	c := candidatesFor(path, base)
	for _, p := range patterns {
		p = normalizeExactPattern(p)
		if p == c.rel || p == c.full || c.parentRel != nil && (p == *c.parentRel || p == *c.parentFull) {
			return true
		}
	}
	return false
}
func isEnabledByOverrides(path string, patterns []string, base string) bool {
	var excludes, includes, forceExcludes []string
	for _, p := range overridePatterns(patterns) {
		switch p[0] {
		case '!':
			excludes = append(excludes, p[1:])
		case '+':
			includes = append(includes, p[1:])
		case '-':
			forceExcludes = append(forceExcludes, p[1:])
		}
	}
	enabled := !matchesAnyPattern(path, excludes, base)
	if matchesAnyExactPattern(path, includes, base) {
		enabled = true
	}
	if matchesAnyExactPattern(path, forceExcludes, base) {
		enabled = false
	}
	return enabled
}
func applyPatterns(paths []string, patterns []string, base string) []string {
	var includes, excludes, forceIncludes, forceExcludes []string
	for _, p := range patterns {
		if strings.HasPrefix(p, "+") {
			forceIncludes = append(forceIncludes, p[1:])
		} else if strings.HasPrefix(p, "-") {
			forceExcludes = append(forceExcludes, p[1:])
		} else if strings.HasPrefix(p, "!") {
			excludes = append(excludes, p[1:])
		} else {
			includes = append(includes, p)
		}
	}
	result := make([]string, 0, len(paths))
	for _, p := range paths {
		if len(includes) == 0 || matchesAnyPattern(p, includes, base) {
			result = append(result, p)
		}
	}
	if len(excludes) > 0 {
		kept := result[:0]
		for _, p := range result {
			if !matchesAnyPattern(p, excludes, base) {
				kept = append(kept, p)
			}
		}
		result = kept
	}
	for _, p := range paths {
		if !containsString(result, p) && matchesAnyExactPattern(p, forceIncludes, base) {
			result = append(result, p)
		}
	}
	if len(forceExcludes) > 0 {
		kept := result[:0]
		for _, p := range result {
			if !matchesAnyExactPattern(p, forceExcludes, base) {
				kept = append(kept, p)
			}
		}
		result = kept
	}
	return result
}

// GlobPaths walks root and returns matching files and directories in path order.
func GlobPaths(pattern, root string) []string {
	pattern = strings.TrimPrefix(pattern, "./")
	matcher, ok := globRegexp(pattern)
	if !ok {
		return nil
	}
	allowDot := strings.HasPrefix(pattern, ".") || strings.Contains(pattern, "/.")
	var matches []string
	stack := []string{root}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, e := os.ReadDir(dir)
		if e != nil {
			continue
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			info, e := os.Stat(path)
			if e != nil {
				continue
			}
			rel := PathRelative(root, path)
			dot := false
			for _, seg := range strings.Split(rel, "/") {
				if strings.HasPrefix(seg, ".") {
					dot = true
					break
				}
			}
			if !(dot && !allowDot) && rel != "" && matcher.MatchString(rel) {
				matches = append(matches, path)
			}
			if info.IsDir() {
				stack = append(stack, path)
			}
		}
	}
	sort.Strings(matches)
	return matches
}
