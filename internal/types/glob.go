package types

import (
	"fmt"
	"regexp"
	"strings"
)

// GlobRegexp translates a slash-sensitive glob with brace alternatives into a regexp body.
func GlobRegexp(pattern string) (string, error) {
	var out strings.Builder
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				if i+2 < len(pattern) && pattern[i+2] == '/' {
					out.WriteString("(?:.*/)?")
					i += 2
				} else {
					out.WriteString(".*")
					i++
				}
			} else {
				out.WriteString("[^/]*")
			}
		case '?':
			out.WriteString("[^/]")
		case '[':
			j := i + 1
			if j < len(pattern) && pattern[j] == '!' {
				j++
			}
			if j < len(pattern) && pattern[j] == ']' {
				j++
			}
			for j < len(pattern) && pattern[j] != ']' {
				j++
			}
			if j == len(pattern) {
				return "", fmt.Errorf("unclosed character class")
			}
			class := pattern[i+1 : j]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			out.WriteByte('[')
			out.WriteString(class)
			out.WriteByte(']')
			i = j
		case '{':
			j, depth := i+1, 1
			for ; j < len(pattern) && depth > 0; j++ {
				if pattern[j] == '{' {
					depth++
				}
				if pattern[j] == '}' {
					depth--
				}
			}
			if depth != 0 {
				return "", fmt.Errorf("unclosed alternation")
			}
			inner := pattern[i+1 : j-1]
			alternatives := strings.Split(inner, ",")
			if len(alternatives) < 2 {
				return "", fmt.Errorf("alternation requires multiple alternatives")
			}
			out.WriteString("(?:")
			for n, alternative := range alternatives {
				if n > 0 {
					out.WriteByte('|')
				}
				compiled, err := GlobRegexp(alternative)
				if err != nil {
					return "", err
				}
				out.WriteString(compiled)
			}
			out.WriteByte(')')
			i = j - 1
		case '}':
			return "", fmt.Errorf("unmatched closing brace")
		case '\\':
			i++
			if i == len(pattern) {
				return "", fmt.Errorf("trailing escape")
			}
			out.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		default:
			out.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	return out.String(), nil
}
