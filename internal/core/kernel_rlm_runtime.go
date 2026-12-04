package core

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

var ThinkingLevels = [...]string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

const DefaultRLMModelSearchLimit = 8
const MaxRLMModelSearchLimit = 20
const rlmSubagentSessionNameMaxLength = 64

type RlmModelInfo struct{ Provider, ID, Name string }

func (m RlmModelInfo) Selector() string { return m.Provider + "/" + m.ID }

type RlmModelMatch struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Selector string `json:"selector"`
}

func normalizeRlmName(value *string, operation string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	name := strings.TrimSpace(*value)
	if name == "" {
		return nil, fmt.Errorf("%s name must not be empty", operation)
	}
	if len([]rune(name)) > rlmSubagentSessionNameMaxLength {
		return nil, fmt.Errorf("%s name must be at most 64 characters", operation)
	}
	return &name, nil
}
func NormalizeRequestedRlmSubagentSessionName(value *string, operation string) (*string, error) {
	return normalizeRlmName(value, operation)
}
func NormalizeRequestedRlmSubagentThinkingLevel(value *string, operation string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	v := strings.ToLower(strings.TrimSpace(*value))
	for _, x := range ThinkingLevels {
		if x == v {
			return &x, nil
		}
	}
	return nil, fmt.Errorf("%s thinking must be one of: %s", operation, strings.Join(ThinkingLevels[:], ", "))
}
func NormalizeRequestedRlmSubagentModel(value *string, operation string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	v := strings.TrimSpace(*value)
	if v == "" {
		return nil, fmt.Errorf("%s model must not be empty", operation)
	}
	return &v, nil
}
func CreateDefaultRlmSubagentSessionName(prompt, childID string) string {
	slug := slugifyRlm(prompt)
	id := strings.TrimPrefix(childID, "sub-")
	var b strings.Builder
	for _, r := range id {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	id = b.String()
	if len([]rune(id)) >= 8 {
		id = string([]rune(id)[len([]rune(id))-8:])
	} else if id == "" {
		id = "child"
	}
	budget := rlmSubagentSessionNameMaxLength - len("subagent--") - len(id)
	if budget < 1 {
		budget = 1
	}
	rs := []rune(slug)
	if len(rs) > budget {
		slug = string(rs[:budget])
	}
	slug = strings.TrimRight(slug, "-")
	if slug == "" {
		slug = "worker"
	}
	return "subagent-" + slug + "-" + id
}
func slugifyRlm(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if base, ok := latinRlmBase(r); ok {
			r = base
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func normalizeModelSearchText(v string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(v) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
func FindRlmModelMatches(query string, models []RlmModelInfo, limit int) []RlmModelMatch {
	q := normalizeModelSearchText(strings.TrimSpace(query))
	type scored struct {
		m RlmModelMatch
		s int
	}
	all := []scored{}
	for _, m := range models {
		sel := m.Selector()
		name := m.Name
		if name == "" {
			name = m.ID
		}
		fields := []string{sel, m.ID, name}
		score := 999
		for i, f := range fields {
			n := normalizeModelSearchText(f)
			if q == "" {
				score = 0
				break
			}
			if n == q && i < score {
				score = i
			}
		}
		if score == 999 {
			for i, f := range fields {
				if strings.HasPrefix(normalizeModelSearchText(f), q) && 3+i < score {
					score = 3 + i
				}
			}
		}
		if score == 999 {
			for i, f := range fields {
				if strings.Contains(normalizeModelSearchText(f), q) && 6+i < score {
					score = 6 + i
				}
			}
		}
		if score < 999 {
			all = append(all, scored{RlmModelMatch{m.Provider, m.ID, name, sel}, score})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].s != all[j].s {
			return all[i].s < all[j].s
		}
		return all[i].m.Selector < all[j].m.Selector
	})
	if limit < 0 {
		limit = 0
	}
	if len(all) > limit {
		all = all[:limit]
	}
	out := make([]RlmModelMatch, len(all))
	for i, v := range all {
		out[i] = v.m
	}
	return out
}
func FindUniqueRlmShortFormModelMatch(reference string, models []RlmModelInfo, fallback *RlmModelInfo) *RlmModelInfo {
	if strings.TrimSpace(reference) == "" {
		return nil
	}
	matches := []*RlmModelInfo{}
	for i := range models {
		if strings.HasSuffix(strings.ToLower(models[i].Selector()), "/"+strings.ToLower(strings.TrimSpace(reference))) {
			matches = append(matches, &models[i])
		}
	}
	if len(matches) == 1 {
		return matches[0]
	}
	if len(matches) == 0 && fallback != nil && strings.HasSuffix(strings.ToLower(fallback.Selector()), "/"+strings.ToLower(strings.TrimSpace(reference))) {
		return fallback
	}
	return nil
}
func FormatRlmModelUnavailableError(reference, target string, models []RlmModelInfo) string {
	base := fmt.Sprintf("Requested %s model %q is unavailable, unauthenticated, or expired", target, reference)
	hint := `selectors use the form "provider/model-id" (e.g. "test-provider/z-ai/glm-5.3")`
	matches := FindRlmModelMatches(reference, models, 3)
	if len(matches) == 0 {
		return base + "; " + hint
	}
	q := []string{}
	for _, m := range matches {
		q = append(q, fmt.Sprintf("%q", m.Selector))
	}
	return base + "; " + hint + "; close matches: " + strings.Join(q, ", ")
}

func KwargsFromPayload(payload json.RawMessage) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(payload, &obj) != nil {
		return map[string]json.RawMessage{}
	}
	var out map[string]json.RawMessage
	if json.Unmarshal(obj["kwargs"], &out) != nil || out == nil {
		return map[string]json.RawMessage{}
	}
	return out
}

func latinRlmBase(r rune) (rune, bool) {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å', 'æ':
		return 'a', true
	case 'ç', 'ć', 'ĉ', 'ċ', 'č':
		return 'c', true
	case 'è', 'é', 'ê', 'ë', 'ē', 'ė', 'ę':
		return 'e', true
	case 'ì', 'í', 'î', 'ï', 'ī', 'ı':
		return 'i', true
	case 'ñ', 'ń', 'ň':
		return 'n', true
	case 'ò', 'ó', 'ô', 'õ', 'ö', 'ø':
		return 'o', true
	case 'ù', 'ú', 'û', 'ü', 'ū':
		return 'u', true
	case 'ý', 'ÿ':
		return 'y', true
	case 'ß':
		return 's', true
	case 'ž', 'ź', 'ż':
		return 'z', true
	}
	return r, false
}
