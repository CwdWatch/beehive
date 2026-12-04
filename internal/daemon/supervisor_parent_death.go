package daemon

import "encoding/json"

const (
	ChildCloseRetryAttempts uint32 = 3
	ChildCloseRetryDelayMS  uint64 = 5_000
)

// ChildNamesParent matches the durable runtimeMetadata parent identity on a descriptor.
func ChildNamesParent(createCommand json.RawMessage, parentID string) bool {
	var command struct {
		RuntimeMetadata json.RawMessage `json:"runtimeMetadata"`
	}
	if json.Unmarshal(createCommand, &command) != nil || len(command.RuntimeMetadata) == 0 {
		return false
	}
	var metadata struct {
		ParentActiveSessionID string `json:"parentActiveSessionId"`
	}
	if json.Unmarshal(command.RuntimeMetadata, &metadata) != nil {
		return false
	}
	return metadata.ParentActiveSessionID != "" && metadata.ParentActiveSessionID == parentID
}
