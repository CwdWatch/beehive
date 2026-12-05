package core

import (
	"os"
	"strings"

	"golang.org/x/text/unicode/norm"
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
	parts := []string{}
	initialized := false
	for _, part := range []string{base, path} {
		if strings.HasPrefix(part, "/") {
			parts = parts[:0]
			initialized = true
		} else if !initialized {
			cwd, _ := os.Getwd()
			for _, segment := range strings.Split(strings.TrimPrefix(cwd, "/"), "/") {
				if segment != "" {
					parts = append(parts, segment)
				}
			}
			initialized = true
		}
		for _, segment := range strings.Split(part, "/") {
			switch segment {
			case "", ".":
			case "..":
				if len(parts) > 0 {
					parts = parts[:len(parts)-1]
				}
			default:
				parts = append(parts, segment)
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
func macOSScreenshotPath(filePath string) string {
	chars := []rune(filePath)
	var out strings.Builder
	out.Grow(len(filePath))
	for i := 0; i < len(chars); {
		if i+3 < len(chars) && chars[i] == ' ' &&
			(chars[i+1] == 'A' || chars[i+1] == 'a' || chars[i+1] == 'P' || chars[i+1] == 'p') &&
			(chars[i+2] == 'M' || chars[i+2] == 'm') && chars[i+3] == '.' {
			out.WriteRune(' ')
			out.WriteRune(rune(strings.ToUpper(string(chars[i+1]))[0]))
			out.WriteRune('M')
			out.WriteRune('.')
			i += 4
			continue
		}
		out.WriteRune(chars[i])
		i++
	}
	return out.String()
}

func readPathCandidateExists(filePath string) bool {
	_, err := os.Stat(filePath)
	return err == nil
}

func ResolveReadPath(filePath, cwd string) string {
	resolved := ResolveToCwd(filePath, cwd)
	if readPathCandidateExists(resolved) {
		return resolved
	}
	amPM := macOSScreenshotPath(resolved)
	if amPM != resolved && readPathCandidateExists(amPM) {
		return amPM
	}
	nfd := norm.NFD.String(resolved)
	if nfd != resolved && readPathCandidateExists(nfd) {
		return nfd
	}
	curly := strings.ReplaceAll(resolved, "'", "’")
	if curly != resolved && readPathCandidateExists(curly) {
		return curly
	}
	nfdCurly := strings.ReplaceAll(nfd, "'", "’")
	if nfdCurly != resolved && readPathCandidateExists(nfdCurly) {
		return nfdCurly
	}
	return resolved
}
