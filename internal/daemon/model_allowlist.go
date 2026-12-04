package daemon

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

type DaemonAllowlistKind uint8

const (
	AllowlistUnrestricted DaemonAllowlistKind = iota
	AllowlistPatterns
	AllowlistSelected
	AllowlistUnreadable
)

// DaemonAllowlist stores the worker's model policy; unreadable policies fail closed.
type DaemonAllowlist struct {
	Kind   DaemonAllowlistKind
	Values []string
	Reason string
}

func SessionModelOverride(models []string, exact bool) DaemonAllowlist {
	if len(models) == 0 {
		return DaemonAllowlist{Kind: AllowlistUnrestricted}
	}
	if exact {
		return DaemonAllowlist{Kind: AllowlistSelected, Values: models}
	}
	return DaemonAllowlist{Kind: AllowlistPatterns, Values: models}
}
func (a DaemonAllowlist) Allows(selector string) bool {
	switch a.Kind {
	case AllowlistUnrestricted:
		return true
	case AllowlistSelected:
		for _, v := range a.Values {
			if v == selector {
				return true
			}
		}
		return false
	case AllowlistPatterns:
		for _, p := range a.Values {
			if modelPatternMatches(selector, p) {
				return true
			}
		}
		return false
	case AllowlistUnreadable:
		return false
	}
	return false
}
func modelPatternMatches(selector, pattern string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	selector = strings.ToLower(selector)
	if pattern == "" {
		return false
	}
	bare := ""
	if _, id, ok := strings.Cut(selector, "/"); ok {
		bare = id
	}
	if !strings.ContainsAny(pattern, "*?[") {
		return pattern == selector || bare == pattern
	}
	match, err := path.Match(pattern, selector)
	if err == nil && match {
		return true
	}
	match, err = path.Match(pattern, bare)
	return err == nil && bare != "" && match
}

func (a DaemonAllowlist) AllowsModel(provider, id string) bool {
	if a.Kind == AllowlistUnrestricted {
		return true
	}
	if a.Kind == AllowlistSelected {
		for _, v := range a.Values {
			if v == provider+"/"+id {
				return true
			}
		}
		return false
	}
	return a.Allows(provider + "/" + id)
}

// LoadGlobalModelAllowlist mirrors global-scope settings loading and fails closed on malformed policy data.
func LoadGlobalModelAllowlist(document []byte, readErr error) DaemonAllowlist {
	if readErr != nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: readErr.Error()}
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(document, &root); err != nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: err.Error()}
	}
	if root == nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: "the global settings document is not a JSON object"}
	}
	raw, exists := root["allowedModels"]
	if !exists || string(raw) == "null" {
		return DaemonAllowlist{Kind: AllowlistUnrestricted}
	}
	var values []json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: "allowedModels is present but is not an array of strings"}
	}
	models := make([]string, 0, len(values))
	for _, item := range values {
		var value string
		if err := json.Unmarshal(item, &value); err != nil {
			return DaemonAllowlist{Kind: AllowlistUnreadable, Reason: "allowedModels is present but is not an array of strings"}
		}
		value = strings.TrimSpace(value)
		if value != "" {
			models = append(models, value)
		}
	}
	if len(models) == 0 {
		return DaemonAllowlist{Kind: AllowlistUnrestricted}
	}
	return DaemonAllowlist{Kind: AllowlistPatterns, Values: models}
}

// IntersectModelPolicy applies a closer workflow restriction without widening its parent's policy.
func IntersectModelPolicy(parent DaemonAllowlist, models []string, exact bool) DaemonAllowlist {
	if parent.Kind == AllowlistUnreadable {
		return parent
	}
	if models == nil {
		return parent
	}
	if len(models) == 0 {
		return DaemonAllowlist{Kind: AllowlistSelected, Values: []string{}}
	}
	selected := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if parent.Allows(model) {
			selected = append(selected, model)
			continue
		}
		if !exact && parent.Kind == AllowlistPatterns {
			// Preserve narrower patterns only when their full selector is still admitted.
			for _, allowed := range parent.Values {
				if modelPatternMatches(model, allowed) {
					selected = append(selected, model)
					break
				}
			}
		}
	}
	if !exact && parent.Kind == AllowlistUnrestricted {
		return DaemonAllowlist{Kind: AllowlistPatterns, Values: models}
	}
	return DaemonAllowlist{Kind: AllowlistSelected, Values: selected}
}

// AssertModelAllowed returns the refusal message with the resolved selector.
func AssertModelAllowed(allowlist DaemonAllowlist, selector string) error {
	if allowlist.Allows(selector) {
		return nil
	}
	return fmt.Errorf("Model %q is not allowed by this session's model policy", selector)
}
