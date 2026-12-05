package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestSettingsEnumWireValuesAndThinkingConversion(t *testing.T) {
	var queue QueueModeSetting
	if err := json.Unmarshal([]byte(`"oneAtATime"`), &queue); err != nil || queue != QueueModeOneAtATime {
		t.Fatalf("legacy queue value = %q, err=%v", queue, err)
	}
	if raw, err := json.Marshal(queue); err != nil || string(raw) != `"one-at-a-time"` {
		t.Fatalf("canonical queue value = %s, err=%v", raw, err)
	}
	var transport TransportSetting
	if err := json.Unmarshal([]byte(`"unknown"`), &transport); err == nil {
		t.Fatal("unknown transport was accepted")
	}
	for _, level := range []ThinkingLevelSetting{ThinkingLevelOff, ThinkingLevelMinimal, ThinkingLevelLow, ThinkingLevelMedium, ThinkingLevelHigh, ThinkingLevelXhigh, ThinkingLevelMax} {
		if got := level.ModelLevel(); got != types.ModelThinkingLevel(level) {
			t.Fatalf("model-level conversion for %q = %q", level, got)
		}
		if got := ThinkingLevelSettingFromModelLevel(types.ModelThinkingLevel(level)); got != level {
			t.Fatalf("settings-level conversion for %q = %q", level, got)
		}
	}
	if got := WebSearchProviderSerper.ID(); got != SERPER_CREDENTIAL_ID {
		t.Fatalf("serper provider ID = %q", got)
	}
	if got := WebSearchProviderChatGPT.APIKeyEnv(); got != nil {
		t.Fatalf("ChatGPT API key env = %q, want nil", *got)
	}
}

func TestAutonomousLimitSettingsAcceptOnlyNumberOrString(t *testing.T) {
	for _, raw := range []string{`2`, `1.5`, `-1`, `"unlimited"`} {
		var limit AutonomousLimitSetting
		if err := json.Unmarshal([]byte(raw), &limit); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		encoded, err := json.Marshal(limit)
		if err != nil || string(encoded) != raw {
			t.Fatalf("round-trip %s = %s, err=%v", raw, encoded, err)
		}
	}
	for _, raw := range []string{`null`, `true`, `[]`, `{}`} {
		var limit AutonomousLimitSetting
		if err := json.Unmarshal([]byte(raw), &limit); err == nil {
			t.Fatalf("accepted invalid autonomous limit %s", raw)
		}
	}
}
