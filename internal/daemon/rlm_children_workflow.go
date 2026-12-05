package daemon

import (
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
)

type WorkflowMemoryScope string

const (
	WorkflowMemoryLocal  WorkflowMemoryScope = "local"
	WorkflowMemoryGlobal WorkflowMemoryScope = "global"
)

// WorkflowMemoryScopeFromValue validates the local/global scope wire value.
func WorkflowMemoryScopeFromValue(value any) (WorkflowMemoryScope, error) {
	scope, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("workflow memory scope must be \"local\" or \"global\"")
	}
	switch scope {
	case "local":
		return WorkflowMemoryLocal, nil
	case "global":
		return WorkflowMemoryGlobal, nil
	default:
		return "", fmt.Errorf("workflow memory scope must be \"local\" or \"global\"")
	}
}

// WorkflowEffort rejects a requested effort that conflicts with inherited policy.
func WorkflowEffort(requested, inherited *string, field string) (*string, error) {
	if requested != nil {
		level := core.ThinkingLevelSetting(*requested)
		if level.ModelLevel() == "" {
			return nil, fmt.Errorf("invalid workflow %s: %q", field, *requested)
		}
	}
	if requested != nil && inherited != nil && *requested != *inherited {
		return nil, fmt.Errorf("workflow %s conflicts with the caller's child effort policy", field)
	}
	if requested != nil {
		return requested, nil
	}
	return inherited, nil
}
