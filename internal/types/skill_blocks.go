package types

import (
	"strings"
	"unicode"
)

type ParsedSkillBlock struct {
	Name, Location, Content string
	UserMessage             *string
}

const SkillReferencePrefix = "/skill:"

func ParseSkillBlock(text string) *ParsedSkillBlock {
	const open = "<skill name=\""
	if !strings.HasPrefix(text, open) {
		return nil
	}
	r := text[len(open):]
	i := strings.IndexByte(r, '"')
	if i < 0 {
		return nil
	}
	name := r[:i]
	r = r[i+1:]
	const loc = " location=\""
	if !strings.HasPrefix(r, loc) {
		return nil
	}
	r = r[len(loc):]
	i = strings.IndexByte(r, '"')
	if i < 0 {
		return nil
	}
	location := r[:i]
	body := r[i+1:]
	if !strings.HasPrefix(body, ">\n") {
		return nil
	}
	body = body[2:]
	for start := 0; start < len(body); {
		j := strings.Index(body[start:], "\n</skill>")
		if j < 0 {
			return nil
		}
		end := start + j
		tail := body[end+len("\n</skill>"):]
		var msg *string
		if tail == "" {
		} else if strings.HasPrefix(tail, "\n\n") {
			m := strings.TrimSpace(tail[2:])
			if m != "" {
				msg = &m
			}
		} else {
			start = end + 1
			continue
		}
		return &ParsedSkillBlock{name, location, body[:end], msg}
	}
	return nil
}
func SkillReferences(text string) []string {
	seen := map[string]bool{}
	out := []string{}
	fence, inline, start := false, false, true
	for i := 0; i < len(text); {
		if strings.HasPrefix(text[i:], "```") {
			fence = !fence
			i += 3
			start = false
			continue
		}
		r := []rune(text[i:])[0]
		n := len(string(r))
		if r == '`' && !fence {
			inline = !inline
		} else if start && !fence && !inline && strings.HasPrefix(text[i:], SkillReferencePrefix) {
			tail := text[i+len(SkillReferencePrefix):]
			j := strings.IndexFunc(tail, unicode.IsSpace)
			if j < 0 {
				j = len(tail)
			}
			name := tail[:j]
			valid := name != ""
			for _, c := range name {
				valid = valid && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_')
			}
			if valid && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
		start = unicode.IsSpace(r)
		i += n
	}
	return out
}
