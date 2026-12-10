package core

import (
	"encoding/json"
	"math"

	"github.com/csmoke66/beehive/internal/types"
)

const windowSnapshotVersion = 16

type WindowStats struct {
	TotalMessages     uint64            `json:"total_messages"`
	UserMessages      uint64            `json:"user_messages"`
	AssistantMessages uint64            `json:"assistant_messages"`
	ToolResults       uint64            `json:"tool_results"`
	ToolCalls         uint64            `json:"tool_calls"`
	Input             uint64            `json:"input"`
	Output            uint64            `json:"output"`
	CacheRead         uint64            `json:"cache_read"`
	CacheWrite        uint64            `json:"cache_write"`
	Cost              float64           `json:"cost"`
	DisplayRows       map[string]uint64 `json:"display_rows"`
}

func (s WindowStats) MarshalJSON() ([]byte, error) {
	if s.DisplayRows == nil {
		s.DisplayRows = make(map[string]uint64)
	}
	type statsAlias WindowStats
	return json.Marshal(struct {
		*statsAlias
		Cost uint64 `json:"cost"`
	}{statsAlias: (*statsAlias)(&s), Cost: math.Float64bits(s.Cost)})
}
func (s *WindowStats) UnmarshalJSON(data []byte) error {
	var value struct {
		TotalMessages     uint64            `json:"total_messages"`
		UserMessages      uint64            `json:"user_messages"`
		AssistantMessages uint64            `json:"assistant_messages"`
		ToolResults       uint64            `json:"tool_results"`
		ToolCalls         uint64            `json:"tool_calls"`
		Input             uint64            `json:"input"`
		Output            uint64            `json:"output"`
		CacheRead         uint64            `json:"cache_read"`
		CacheWrite        uint64            `json:"cache_write"`
		Cost              uint64            `json:"cost"`
		DisplayRows       map[string]uint64 `json:"display_rows"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*s = WindowStats{TotalMessages: value.TotalMessages, UserMessages: value.UserMessages, AssistantMessages: value.AssistantMessages, ToolResults: value.ToolResults, ToolCalls: value.ToolCalls, Input: value.Input, Output: value.Output, CacheRead: value.CacheRead, CacheWrite: value.CacheWrite, Cost: math.Float64frombits(value.Cost), DisplayRows: value.DisplayRows}
	return nil
}

type windowSnapshot struct {
	Version               uint32             `json:"version"`
	Header                string             `json:"header"`
	Start                 uint64             `json:"start"`
	Leaf                  string             `json:"leaf"`
	Thinking              string             `json:"thinking"`
	ThinkingPresent       bool               `json:"thinking_present"`
	Tier                  *types.ServiceTier `json:"tier"`
	TierPresent           bool               `json:"tier_present"`
	Model                 *[2]string         `json:"model"`
	BoundaryModel         *[2]string         `json:"boundary_model"`
	Metadata              []string           `json:"metadata"`
	MessageCount          uint64             `json:"message_count"`
	CompactionCount       uint64             `json:"compaction_count"`
	Stats                 WindowStats        `json:"stats"`
	FirstUser             json.RawMessage    `json:"first_user"`
	Goal                  *types.GoalState   `json:"goal"`
	AnthropicWarningShown bool               `json:"anthropic_warning_shown"`
	NonBootstrap          bool               `json:"non_bootstrap"`
	RetainedWholeFile     bool               `json:"retained_whole_file"`
}

func (s windowSnapshot) MarshalJSON() ([]byte, error) {
	if s.Metadata == nil {
		s.Metadata = []string{}
	}
	type snapshotAlias windowSnapshot
	return json.Marshal(snapshotAlias(s))
}

type WindowReadStats struct {
	JSONLBytes  uint64      `json:"jsonlBytes"`
	JSONLRanges [][2]uint64 `json:"jsonlRanges"`
	CacheBytes  uint64      `json:"cacheBytes"`
	CacheHit    bool        `json:"cacheHit"`
}

func entryString(fields map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(fields[key], &s)
	return s
}
func entryBool(fields map[string]json.RawMessage, key string) bool {
	var b bool
	_ = json.Unmarshal(fields[key], &b)
	return b
}
func updateWindowSnapshot(snapshot *windowSnapshot, entry types.FileEntry) {
	if entry.Unknown {
		snapshot.NonBootstrap = true
		return
	}
	fields := entry.Fields.Values
	if entry.Type != "session" && entry.Type != "model_change" && entry.Type != "thinking_level_change" && entry.Type != "service_tier_change" {
		snapshot.NonBootstrap = true
	}
	if entry.Type == "custom" {
		customType := entryString(fields, "customType")
		var data map[string]json.RawMessage
		_ = json.Unmarshal(fields["data"], &data)
		if customType == AnthropicWarningShownCustomType && entryBool(data, "shown") {
			snapshot.AnthropicWarningShown = true
		}
		if customType == GoalStateCustomType {
			var persisted any
			if json.Unmarshal(fields["data"], &persisted) == nil && IsPersistedGoalState(persisted) {
				var state types.GoalState
				if json.Unmarshal(fields["data"], &state) == nil {
					state = NormalizeGoalState(state)
					snapshot.Goal = &state
				}
			}
		}
	}
	switch entry.Type {
	case "thinking_level_change":
		snapshot.Thinking = entryString(fields, "thinkingLevel")
		snapshot.ThinkingPresent = true
	case "service_tier_change":
		var tier *types.ServiceTier
		_ = json.Unmarshal(fields["serviceTier"], &tier)
		snapshot.Tier = tier
		snapshot.TierPresent = true
	case "model_change":
		snapshot.Model = &[2]string{entryString(fields, "provider"), entryString(fields, "modelId")}
	case "message":
		snapshot.MessageCount++
		var message map[string]json.RawMessage
		_ = json.Unmarshal(fields["message"], &message)
		role := entryString(message, "role")
		if role == "assistant" {
			snapshot.Model = &[2]string{entryString(message, "provider"), entryString(message, "model")}
		}
		if len(snapshot.FirstUser) == 0 && role == "user" {
			snapshot.FirstUser = append(json.RawMessage(nil), fields["message"]...)
		}
	}
}
