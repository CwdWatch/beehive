package ai

import "strings"

// normalizeAnthropicToolCallID produces the restricted ID accepted by Messages APIs.
func normalizeAnthropicToolCallID(id string) string {
	var b strings.Builder
	count := 0
	for _, r := range id {
		if count == 64 {
			break
		}
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			r = '_'
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}
