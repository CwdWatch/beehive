package daemon

import (
	"encoding/json"
	"fmt"
	"path/filepath"
)

type NameScope struct {
	ID                string
	Name              string
	Depth             uint32
	ParentSessionID   *string
	ParentSessionPath *string
}

func NameUnavailableError(name string, depth uint32) string {
	return fmt.Sprintf("Agent name %q is unavailable: an agent of that name already exists at depth %d under this parent", name, depth)
}
func ReservationKey(scope NameScope) string {
	parentType, parentValue := "root", ""
	if scope.Depth != 0 {
		if scope.ParentSessionPath != nil {
			parentType = "path"
			if p, err := filepath.Abs(*scope.ParentSessionPath); err == nil {
				parentValue = filepath.Clean(p)
			} else {
				parentValue = filepath.Clean(*scope.ParentSessionPath)
			}
		} else if scope.ParentSessionID != nil {
			parentType = "id"
			parentValue = *scope.ParentSessionID
		}
	}
	key, _ := json.Marshal([]any{scope.Depth, parentType, parentValue, scope.Name})
	return string(key)
}
