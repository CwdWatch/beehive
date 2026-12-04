package ai

import "strings"

// ApplyOpenCodeHeaders adds conversation identity for OpenCode routes without
// overriding headers explicitly supplied by the caller.
func ApplyOpenCodeHeaders(headers *[][2]string, provider string, sessionID *string) {
	if provider != "opencode" && provider != "opencode-go" {
		return
	}
	userAgent := "beehive"
	for _, item := range []struct {
		name  string
		value *string
	}{
		{"User-Agent", &userAgent}, {"x-opencode-session", sessionID},
	} {
		if item.value == nil {
			continue
		}
		exists := false
		for _, h := range *headers {
			if strings.EqualFold(h[0], item.name) {
				exists = true
				break
			}
		}
		if !exists {
			*headers = append(*headers, [2]string{item.name, *item.value})
		}
	}
}
