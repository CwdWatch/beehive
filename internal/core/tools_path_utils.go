package core

import (
	"os"
	"strings"
	"unicode"
)

func normalizeUnicodeSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\u00a0' || (r >= '\u2000' && r <= '\u200a') || r == '\u202f' || r == '\u205f' || r == '\u3000' {
			return ' '
		}
		return r
	}, s)
}
func posixJoin(a, b string) string {
	parts := []string{}
	for _, part := range []string{a, b} {
		for _, s := range strings.Split(part, "/") {
			switch s {
			case "", ".":
			case "..":
				if len(parts) > 0 {
					parts = parts[:len(parts)-1]
				}
			default:
				parts = append(parts, s)
			}
		}
	}
	out := strings.Join(parts, "/")
	if strings.HasPrefix(a, "/") {
		out = "/" + out
	}
	if out == "" {
		return "."
	}
	return out
}
func expandPathPlatform(filePath string, home *string) string {
	s := normalizeUnicodeSpaces(strings.TrimPrefix(filePath, "@"))
	if home == nil {
		return s
	}
	if s == "~" {
		return *home
	}
	if strings.HasPrefix(s, "~/") {
		return posixJoin(*home, strings.TrimPrefix(s, "~/"))
	}
	return s
}
func ExpandPath(filePath string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return expandPathPlatform(filePath, nil)
	}
	return expandPathPlatform(filePath, &home)
}
func NodePathResolve(base, path string) string {
	cwd, _ := os.Getwd()
	parts := []string{}
	for _, part := range []string{base, path} {
		if strings.HasPrefix(part, "/") {
			parts = parts[:0]
		} else if len(parts) == 0 && !strings.HasPrefix(base, "/") && part == base {
			for _, s := range strings.Split(strings.TrimPrefix(cwd, "/"), "/") {
				if s != "" {
					parts = append(parts, s)
				}
			}
		}
		for _, s := range strings.Split(part, "/") {
			switch s {
			case "", ".":
			case "..":
				if len(parts) > 0 {
					parts = parts[:len(parts)-1]
				}
			default:
				parts = append(parts, s)
			}
		}
	}
	return "/" + strings.Join(parts, "/")
}
func ResolveToCwd(filePath, cwd string) string {
	expanded := ExpandPath(filePath)
	if strings.HasPrefix(expanded, "/") {
		return expanded
	}
	return NodePathResolve(cwd, expanded)
}
func ResolveReadPath(filePath, cwd string) string {
	resolved := ResolveToCwd(filePath, cwd)
	candidates := []string{strings.NewReplacer(" AM.", " AM.", " PM.", " PM.", " am.", " AM.", " pm.", " PM.").Replace(resolved)}
	_ = unicode.IsSpace
	for _, c := range candidates {
		if _, e := os.Stat(c); e == nil {
			return c
		}
	}
	return resolved
}
