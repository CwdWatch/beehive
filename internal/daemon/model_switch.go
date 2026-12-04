package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
)

var thinkingLevels = [...]string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// ParseThinkingLevel validates the wire-level spelling accepted by set_thinking_level.
func ParseThinkingLevel(value string) (string, error) {
	for _, level := range thinkingLevels {
		if value == level {
			return level, nil
		}
	}
	return "", fmt.Errorf("Invalid thinking level %q. Valid values: %s", value, strings.Join(thinkingLevels[:], ", "))
}

// ModelSelectionPayload is the set_model wire request body.
type ModelSelectionPayload struct {
	Provider string `json:"provider"`
	ModelID  string `json:"modelId"`
}

func ParseModelSelectionPayload(payload json.RawMessage) (ModelSelectionPayload, error) {
	var request ModelSelectionPayload
	if err := json.Unmarshal(payload, &request); err != nil {
		return request, err
	}
	if request.Provider == "" {
		return request, fmt.Errorf("set_model requires a provider")
	}
	if request.ModelID == "" {
		return request, fmt.Errorf("set_model requires a modelId")
	}
	return request, nil
}
