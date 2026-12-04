package daemon

import (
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
