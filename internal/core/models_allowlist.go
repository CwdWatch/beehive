package core

import (
	"fmt"
	"path"
	"strings"

	"github.com/csmoke66/beehive/internal/ai"
)

type ModelAllowlistRefusal struct{ Selector string }

func (e ModelAllowlistRefusal) Error() string {
	return fmt.Sprintf("Model \"%s\" is blocked by the daemon model allowlist for sub-agents. Pick an allowed model or change this session's list in /settings → Agents.", e.Selector)
}

func ModelAllowed(selector string, allowlist []string) bool {
	for _, pattern := range allowlist {
		if patternMatchesSelector(pattern, selector) {
			return true
		}
	}
	return false
}

func patternMatchesSelector(pattern, selector string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	if pattern == "" {
		return false
	}
	selector = strings.ToLower(selector)
	var bareID string
	hasBareID := false
	if !namesAProvider(pattern) {
		if _, id, ok := strings.Cut(selector, "/"); ok {
			bareID, hasBareID = id, true
		}
	}
	if !strings.ContainsAny(pattern, "*?[") {
		return pattern == selector || hasBareID && pattern == bareID
	}
	return globMatches(pattern, selector) || hasBareID && globMatches(pattern, bareID)
}

func namesAProvider(pattern string) bool {
	provider, _, ok := strings.Cut(pattern, "/")
	if !ok {
		return false
	}
	for _, known := range ai.GetProviders() {
		if provider == known {
			return true
		}
	}
	return false
}

func globMatches(pattern, value string) bool {
	// globset treats slash as an ordinary character; path.Match normally treats it as a separator.
	pattern = strings.ReplaceAll(pattern, "/", "\x00")
	value = strings.ReplaceAll(value, "/", "\x00")
	matched, err := path.Match(pattern, value)
	return err == nil && matched
}
