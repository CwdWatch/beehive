package core

import (
	"bytes"
	"encoding/json"
	"strconv"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

type ReleaseToolOutputsKind uint8

const (
	ReleaseToolOutputsLast ReleaseToolOutputsKind = iota
	ReleaseToolOutputsAll
	ReleaseToolOutputsCurrent
	ReleaseToolOutputsExplicit
	ReleaseToolOutputsExchanges
	ReleaseToolOutputsTail
)

type ReleaseToolOutputs struct {
	Kind      ReleaseToolOutputsKind
	IDs       []string
	Exchanges []json.RawMessage
	Batches   uint64
}

type ReleaseEffect uint8

const (
	ReleaseEffectKeep ReleaseEffect = iota
	ReleaseEffectBody
	ReleaseEffectOmit
)

type ReleasedExchangeKey struct {
	ToolCallID         string
	AssistantTimestamp uint64
	ResultTimestamp    uint64
}

type releaseCallKey struct {
	id        string
	timestamp uint64
}
type releaseResultKey struct {
	id        string
	timestamp uint64
}

// ParseReleaseToolOutputs validates an agent-requested tool-result projection.
func ParseReleaseToolOutputs(raw json.RawMessage, toolName string, isError bool) *ReleaseToolOutputs {
	if isError || toolName != types.PythonToolName {
		return nil
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return nil
	}
	switch value := value.(type) {
	case string:
		switch value {
		case "last":
			return &ReleaseToolOutputs{Kind: ReleaseToolOutputsLast}
		case "all":
			return &ReleaseToolOutputs{Kind: ReleaseToolOutputsAll}
		case "current":
			return &ReleaseToolOutputs{Kind: ReleaseToolOutputsCurrent}
		}
	case []any:
		if len(value) == 0 {
			return nil
		}
		ids := make([]string, 0, len(value))
		for _, item := range value {
			id, ok := item.(string)
			if !ok || id == "" {
				return nil
			}
			ids = append(ids, id)
		}
		return &ReleaseToolOutputs{Kind: ReleaseToolOutputsExplicit, IDs: ids}
	case map[string]any:
		if records, ok := value["exchanges"].([]any); ok {
			out := make([]json.RawMessage, 0, len(records))
			for _, record := range records {
				encoded, err := json.Marshal(record)
				if err != nil {
					return nil
				}
				out = append(out, encoded)
			}
			return &ReleaseToolOutputs{Kind: ReleaseToolOutputsExchanges, Exchanges: out}
		}
		if count, ok := value["tail"].(json.Number); ok {
			batches, err := strconv.ParseUint(count.String(), 10, 64)
			if err == nil {
				return &ReleaseToolOutputs{Kind: ReleaseToolOutputsTail, Batches: batches}
			}
		}
	}
	return nil
}

// LoopReleaseDirective reads a normalized directive from a tool result's details.
func LoopReleaseDirective(result *agent.ToolResultMessage) *ReleaseToolOutputs {
	if result == nil {
		return nil
	}
	raw, err := json.Marshal(result.Details)
	if err != nil {
		return nil
	}
	var details map[string]json.RawMessage
	if json.Unmarshal(raw, &details) != nil {
		return nil
	}
	return ParseReleaseToolOutputs(details["releaseToolOutputs"], result.ToolName, result.IsError)
}

// ResolveLoopTailRelease resolves relative batches before the result is persisted.
func ResolveLoopTailRelease(result *agent.ToolResultMessage, prefix []agent.AgentMessage) {
	if result == nil || result.IsError || result.ToolName != types.PythonToolName {
		return
	}
	rawDetails, err := json.Marshal(result.Details)
	if err != nil {
		return
	}
	var details types.OrderedObject
	if err := json.Unmarshal(rawDetails, &details); err != nil {
		return
	}
	var directive map[string]json.RawMessage
	if err := json.Unmarshal(details.Values["releaseToolOutputs"], &directive); err != nil {
		return
	}
	var tail any
	decoder := json.NewDecoder(bytes.NewReader(directive["tail"]))
	decoder.UseNumber()
	if decoder.Decode(&tail) != nil {
		return
	}
	count, ok := tail.(json.Number)
	if !ok {
		return
	}
	batches, err := strconv.ParseUint(count.String(), 10, 64)
	if err != nil {
		return
	}
	encoded, err := json.Marshal(map[string]any{"exchanges": tailTargets(prefix, result.ToolCallID, batches)})
	if err != nil {
		return
	}
	details.Set("releaseToolOutputs", encoded)
	result.Details = details
}

func tailTargets(prefix []agent.AgentMessage, currentID string, batches uint64) []json.RawMessage {
	targets := make([]json.RawMessage, 0)
	if len(prefix) == 0 {
		return targets
	}
	current := prefix[len(prefix)-1].Assistant
	if current == nil {
		return targets
	}
	found := false
	for _, call := range current.ToolCalls() {
		if call.ID == currentID {
			found = true
			break
		}
	}
	if !found {
		return targets
	}
	history := prefix[:len(prefix)-1]
	prior := LoopReleaseMask(history)
	end := len(history)
	waiting := make(map[string]struct{})
	for batches > 0 {
		owner := -1
		for i := end - 1; i >= 0; i-- {
			if history[i].ToolResult == nil {
				owner = i
				break
			}
		}
		if owner < 0 || history[owner].Assistant == nil {
			break
		}
		results := history[owner+1 : end]
		if len(results) == 0 {
			break
		}
		end = owner
		if releaseEffect(prior, owner) == ReleaseEffectOmit {
			continue
		}
		assistant := history[owner].Assistant
		assistantTimestamp, ok := nonnegativeTimestamp(assistant.Timestamp)
		if !ok {
			break
		}
		complete := true
		for _, call := range assistant.ToolCalls() {
			if call.ID == "" {
				complete = false
				break
			}
			if _, exists := waiting[call.ID]; exists {
				complete = false
				break
			}
			waiting[call.ID] = struct{}{}
		}
		if !complete || len(waiting) != len(results) {
			break
		}
		for _, row := range results {
			result := row.ToolResult
			if result == nil || result.Timestamp < 0 {
				complete = false
				break
			}
			if _, exists := waiting[result.ToolCallID]; !exists {
				complete = false
				break
			}
			delete(waiting, result.ToolCallID)
		}
		if !complete || len(waiting) != 0 {
			break
		}
		for _, row := range results {
			key, _ := json.Marshal([]any{row.ToolResult.ToolCallID, assistantTimestamp, uint64(row.ToolResult.Timestamp)})
			targets = append(targets, key)
		}
		batches--
	}
	return targets
}

// ReleasedExchangeKeys decodes timestamp-qualified exchanges from a directive.
func ReleasedExchangeKeys(records []json.RawMessage) []ReleasedExchangeKey {
	keys := make([]ReleasedExchangeKey, 0, len(records))
	for _, record := range records {
		var parts []json.RawMessage
		if json.Unmarshal(record, &parts) != nil || len(parts) != 3 {
			continue
		}
		var id *string
		var assistantTimestamp, resultTimestamp *uint64
		if json.Unmarshal(parts[0], &id) != nil || json.Unmarshal(parts[1], &assistantTimestamp) != nil || json.Unmarshal(parts[2], &resultTimestamp) != nil || id == nil || assistantTimestamp == nil || resultTimestamp == nil {
			continue
		}
		keys = append(keys, ReleasedExchangeKey{ToolCallID: *id, AssistantTimestamp: *assistantTimestamp, ResultTimestamp: *resultTimestamp})
	}
	return keys
}

// LoopReleaseMask marks result bodies and assistant tool-call rows removed by directives.
func LoopReleaseMask(messages []agent.AgentMessage) []ReleaseEffect {
	mask := make([]ReleaseEffect, len(messages))
	last, all := false, false
	ids := make(map[string]struct{})
	calls := make(map[releaseCallKey]struct{})
	results := make(map[releaseResultKey]struct{})
	hasEffect := false
	for index := len(messages) - 1; index >= 0; index-- {
		message := messages[index]
		action := ReleaseEffectKeep
		if result := message.ToolResult; result != nil {
			directive := LoopReleaseDirective(result)
			timestamp, hasTimestamp := nonnegativeTimestamp(result.Timestamp)
			if hasTimestamp {
				if _, ok := results[releaseResultKey{id: result.ToolCallID, timestamp: timestamp}]; ok {
					action = ReleaseEffectOmit
				}
			}
			if action == ReleaseEffectKeep && (all || last || (directive != nil && directive.Kind == ReleaseToolOutputsCurrent)) {
				action = ReleaseEffectBody
			}
			if action == ReleaseEffectKeep {
				if _, ok := ids[result.ToolCallID]; ok {
					action = ReleaseEffectBody
				}
			}
			last = directive != nil && directive.Kind == ReleaseToolOutputsLast
			if directive != nil {
				switch directive.Kind {
				case ReleaseToolOutputsAll:
					all = true
				case ReleaseToolOutputsExplicit:
					if !all {
						for _, id := range directive.IDs {
							ids[id] = struct{}{}
						}
					}
				case ReleaseToolOutputsExchanges:
					for _, exchange := range ReleasedExchangeKeys(directive.Exchanges) {
						calls[releaseCallKey{id: exchange.ToolCallID, timestamp: exchange.AssistantTimestamp}] = struct{}{}
						results[releaseResultKey{id: exchange.ToolCallID, timestamp: exchange.ResultTimestamp}] = struct{}{}
					}
				}
			}
		} else if assistant := message.Assistant; assistant != nil && len(calls) > 0 {
			if timestamp, ok := nonnegativeTimestamp(assistant.Timestamp); ok {
				toolCalls := assistant.ToolCalls()
				owns := len(toolCalls) > 0
				for _, call := range toolCalls {
					if _, exists := calls[releaseCallKey{id: call.ID, timestamp: timestamp}]; !exists {
						owns = false
						break
					}
				}
				if owns {
					action = ReleaseEffectOmit
				}
			}
		}
		if action != ReleaseEffectKeep {
			mask[index] = action
			hasEffect = true
		}
	}
	if !hasEffect {
		return nil
	}
	return mask
}

func releaseEffect(mask []ReleaseEffect, index int) ReleaseEffect {
	if index < 0 || index >= len(mask) || mask == nil {
		return ReleaseEffectKeep
	}
	return mask[index]
}

func nonnegativeTimestamp(timestamp int64) (uint64, bool) {
	if timestamp < 0 {
		return 0, false
	}
	return uint64(timestamp), true
}
