package core

import (
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"path/filepath"
)

// NewModelRegistryFromAgentDir loads the compiled catalog plus the agent directory's model/auth settings.
func NewModelRegistryFromAgentDir(agentDir string) (*ModelRegistry, error) {
	registry := NewFileModelRegistry(NewFileAuthStorage(agentDir, nil), filepath.Join(agentDir, "models.json"))
	if loadError := registry.GetError(); loadError != nil {
		return nil, fmt.Errorf("%s", *loadError)
	}
	return registry, nil
}

// SetSessionSubagentModels persists exact model selectors for a session's owning policy.
func SetSessionSubagentModels(log string, models []string) error {
	_, err := SetSubagentModelSelectors(log, models)
	return err
}

// SetSessionSubagentEffort persists the sub-agent effort override without changing its model policy.
func SetSessionSubagentEffort(log string, effort *types.ModelThinkingLevel) error {
	var setting *ThinkingLevelSetting
	if effort != nil {
		converted := ThinkingLevelSettingFromModelLevel(*effort)
		setting = &converted
	}
	_, err := SetSubagentEffort(log, setting)
	return err
}

// ReadSessionHeaderMetadata reads the persisted session header metadata.
func ReadSessionHeaderMetadata(path string) (SessionHeaderMetadata, bool) {
	return ReadSessionHeader(path)
}

// SessionSubagentPolicyOwnerLog resolves the session log that owns a descendant's policy.
func SessionSubagentPolicyOwnerLog(sessionFile string, depth uint64) (string, error) {
	if depth > uint64(^uint32(0)) {
		return "", fmt.Errorf("RLM depth %d exceeds the supported session depth", depth)
	}
	return OwnerSessionLog(sessionFile, uint32(depth))
}
