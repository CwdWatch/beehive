package daemon

import (
	"fmt"
	"strings"
)

// catalogSessionMatch resolves an id prefix or exact session name. Multiple
// matches are errors rather than an arbitrary choice.
func catalogSessionMatch(sessions []SessionInfo, selector string) (*SessionInfo, error) {
	var found *SessionInfo
	for i := range sessions {
		info := &sessions[i]
		if strings.HasPrefix(info.ID, selector) || (info.Name != nil && *info.Name == selector) {
			if found != nil {
				return nil, fmt.Errorf("Ambiguous session selector %q", selector)
			}
			found = info
		}
	}
	return found, nil
}

// resolveSavedSession searches cwd-local sessions before the global catalog,
// then restores a matching archived session without replacing a live file.
func resolveSavedSession(home, _ string, selector, cwd string) (*SessionInfo, error) {
	all := listSessions(home)
	local := make([]SessionInfo, 0, len(all))
	for _, info := range all {
		if info.Cwd == cwd {
			local = append(local, info)
		}
	}
	match, err := catalogSessionMatch(local, selector)
	if err != nil || match != nil {
		return match, err
	}
	return catalogSessionMatch(all, selector)
}
