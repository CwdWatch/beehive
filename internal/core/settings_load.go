package core

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/types"
)

var settingsKnownFields = map[string]bool{}

func init() {
	for _, key := range []string{"onboardingShown", "onboardingCompleted", "defaultProvider", "defaultModel", "subagentDefaultModel", "recentModels", "auxiliaryModel", "defaultThinkingLevel", "defaultServiceTier", "rlmMaxDepth", "idleEvictionMinutes", "transport", "steeringMode", "followUpMode", "compaction", "autoRefine", "harnessRefinements", "factory", "telemetry", "branchSummary", "retry", "providerBackupModel", "imageModel", "autonomous", "shellPath", "quietStartup", "shellCommandPrefix", "npmCommand", "mcpServers", "mcpCatalogSources", "packages", "skills", "prompts", "enableSkillCommands", "bundledSkills", "webSearchProvider", "enableBuiltinSkills", "terminal", "images", "enabledModels", "allowedModels", "treeFilterMode", "chatDetail", "thinkingBudgets", "editorPaddingX", "autocompleteMaxVisible", "showHardwareCursor", "emojiShortcodes", "markdown", "warnings", "sessionDir", "requestTiming", "pythonCellTimeoutMs", "webServer", "agentInbox"} {
		settingsKnownFields[key] = true
	}
}

// FromValueLenient parses valid fields independently and drops malformed known fields.
func FromValueLenient(raw json.RawMessage) Settings {
	var obj types.OrderedObject
	if json.Unmarshal(raw, &obj) != nil {
		return Settings{}
	}
	filtered := types.NewOrderedObject()
	for _, key := range obj.Keys {
		value := obj.Values[key]
		if !settingsKnownFields[key] {
			filtered.Set(key, value)
			continue
		}
		var candidate Settings
		if json.Unmarshal(mustObject(key, value), &candidate) == nil {
			filtered.Set(key, value)
		}
	}
	data, _ := json.Marshal(filtered)
	var result Settings
	_ = json.Unmarshal(data, &result)
	return result
}

func migrateAndLoadSettings(raw string) (Settings, *types.OrderedObject, error) {
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return Settings{}, nil, err
	}
	if _, isObject := value.(map[string]any); !isObject {
		return FromValueLenient(json.RawMessage(raw)), nil, nil
	}
	var document types.OrderedObject
	if err := json.Unmarshal([]byte(raw), &document); err != nil {
		return Settings{}, nil, err
	}
	migrateSettingsDocument(&document)
	data, _ := json.Marshal(document)
	return FromValueLenient(data), &document, nil
}

func mustObject(key string, value json.RawMessage) []byte {
	b, _ := json.Marshal(map[string]json.RawMessage{key: value})
	return b
}
