package core

import (
	"fmt"
	"path"
	"strings"
)

type ModelAllowlistRefusal struct{ Selector string }

func (e ModelAllowlistRefusal) Error() string {
	return fmt.Sprintf("Model \"%s\" is blocked by the daemon model allowlist for sub-agents. Pick an allowed model or change this session's list in /settings → Agents.", e.Selector)
}
func ModelAllowed(selector string, allowlist []string) bool {
	selector = strings.ToLower(selector)
	for _, p := range allowlist {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}
		qualified := strings.Contains(p, "/") && strings.HasPrefix(p, "anthropic/") || strings.HasPrefix(p, "openai/") || strings.HasPrefix(p, "google/") || strings.HasPrefix(p, "zai/")
		bare := ""
		if i := strings.IndexByte(selector, '/'); i >= 0 {
			bare = selector[i+1:]
		}
		if !strings.ContainsAny(p, "*?[ ") {
			if p == selector || (!qualified && p == bare) {
				return true
			}
			continue
		}
		if ok, _ := path.Match(p, selector); ok {
			return true
		}
		if !qualified {
			if ok, _ := path.Match(p, bare); ok {
				return true
			}
		}
	}
	return false
}
