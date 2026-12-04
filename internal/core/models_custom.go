package core

import (
	"strings"
	"unicode"
)

// StripJSONComments removes line comments and commas immediately before a JSON closer, without changing quoted strings.
func StripJSONComments(input string) string {
	var b strings.Builder
	quoted, escaped := false, false
	rs := []rune(input)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		if quoted {
			b.WriteRune(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		if c == '"' {
			quoted = true
			b.WriteRune(c)
			continue
		}
		if c == '/' && i+1 < len(rs) && rs[i+1] == '/' {
			for i < len(rs) && rs[i] != '\n' {
				i++
			}
			if i < len(rs) {
				b.WriteRune('\n')
			}
			continue
		}
		b.WriteRune(c)
	}
	s := []rune(b.String())
	var out strings.Builder
	quoted = false
	escaped = false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quoted {
			out.WriteRune(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		if c == '"' {
			quoted = true
			out.WriteRune(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(s) && unicode.IsSpace(s[j]) {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		out.WriteRune(c)
	}
	return out.String()
}
