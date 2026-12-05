package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
)

const SnapshotTargetChunkBytes = 512 * 1024

type SnapshotStream struct {
	ID               string `json:"id"`
	MessageCount     uint64 `json:"messageCount"`
	TargetChunkBytes uint64 `json:"targetChunkBytes"`
}

type SnapshotStreamEvents struct {
	Lines  []json.RawMessage
	Failed json.RawMessage
}

func (e SnapshotStreamEvents) EventLines() []json.RawMessage {
	if e.Failed != nil {
		return []json.RawMessage{e.Failed}
	}
	return e.Lines
}

func AttachClientCapabilities(capabilities []string, present bool) []string {
	if !present {
		capabilities = []string{"attach_snapshot", "event_sequence"}
	}
	allowed := map[string]bool{"attach_snapshot": true, "event_sequence": true, "slim_attach": true, "chunked_snapshot": true, "client_owned_sessions": true, "elide_snapshot_images": true, "windowed_snapshot": true}
	seen := map[string]bool{}
	out := make([]string, 0, len(capabilities))
	for _, c := range capabilities {
		if allowed[c] && !seen[c] {
			out = append(out, c)
			seen[c] = true
		}
	}
	return out
}
func WantsChunked(c []string) bool      { return hasSnapshotCapability(c, "chunked_snapshot") }
func WantsWindowed(c []string) bool     { return hasSnapshotCapability(c, "windowed_snapshot") }
func WantsImageElision(c []string) bool { return hasSnapshotCapability(c, "elide_snapshot_images") }
func hasSnapshotCapability(c []string, target string) bool {
	for _, v := range c {
		if v == target {
			return true
		}
	}
	return false
}

// ElideSnapshotImagePayloads replaces large tool-result image/video payloads
// with empty data while preserving byte counts and image dimensions.
func ElideSnapshotImagePayloads(messages []json.RawMessage) {
	for i, message := range messages {
		messages[i] = elideSnapshotImagePayload(message)
	}
}

func elideSnapshotImagePayload(message json.RawMessage) json.RawMessage {
	var row map[string]json.RawMessage
	if json.Unmarshal(message, &row) != nil {
		return message
	}
	var role string
	if json.Unmarshal(row["role"], &role) != nil || role != "toolResult" {
		return message
	}
	var content []json.RawMessage
	if json.Unmarshal(row["content"], &content) != nil {
		return message
	}
	changed := false
	for j, rawBlock := range content {
		var block map[string]json.RawMessage
		if json.Unmarshal(rawBlock, &block) != nil {
			continue
		}
		var kind, data, mime string
		if json.Unmarshal(block["type"], &kind) != nil || (kind != "image" && kind != "video") || json.Unmarshal(block["data"], &data) != nil || data == "" || json.Unmarshal(block["mimeType"], &mime) != nil {
			continue
		}
		block["elidedBytes"], _ = json.Marshal(len(data))
		if kind == "image" {
			if dimensions := core.GetImageDimensionsPrefix(data, mime, core.ImageDimensionsPrefixBytes); dimensions != nil {
				block["widthPx"], _ = json.Marshal(dimensions.WidthPx)
				block["heightPx"], _ = json.Marshal(dimensions.HeightPx)
			}
		}
		block["data"] = json.RawMessage(`""`)
		content[j], _ = json.Marshal(block)
		changed = true
	}
	if changed {
		row["content"], _ = json.Marshal(content)
		message, _ = json.Marshal(row)
	}
	return message
}

func StreamAttachSnapshot(raw json.RawMessage, activeSessionID string, purpose SnapshotPurpose) (json.RawMessage, []json.RawMessage, error) {
	var data map[string]json.RawMessage
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return nil, nil, fmt.Errorf("Session worker did not provide a snapshot")
	}
	var seq uint64
	if string(data["lastEventSequence"]) == "null" || json.Unmarshal(data["lastEventSequence"], &seq) != nil {
		return nil, nil, fmt.Errorf("Session snapshot is missing its event sequence")
	}
	var cursor map[string]json.RawMessage
	_ = json.Unmarshal(data["lastEventCursor"], &cursor)
	var generation string
	if string(cursor["generation"]) == "null" || json.Unmarshal(cursor["generation"], &generation) != nil {
		return nil, nil, fmt.Errorf("Session snapshot is missing its event cursor")
	}
	var snap map[string]json.RawMessage
	if json.Unmarshal(data["snapshot"], &snap) != nil || snap == nil {
		return nil, nil, fmt.Errorf("Session worker did not provide a snapshot")
	}
	messages := snap["messages"]
	snap["messages"] = json.RawMessage("[]")
	var msgs []json.RawMessage
	count := uint64(0)
	if json.Unmarshal(messages, &msgs) == nil && msgs != nil {
		count = uint64(len(msgs))
	}
	id := fmt.Sprintf("%s-%s-%d", activeSessionID, generation, seq)
	stream, _ := json.Marshal(SnapshotStream{id, count, SnapshotTargetChunkBytes})
	data["snapshot"], _ = json.Marshal(snap)
	data["snapshotStream"] = stream
	if top, ok := data["messages"]; ok {
		var arr []json.RawMessage
		if string(top) == "null" {
			delete(data, "messages")
		} else if json.Unmarshal(top, &arr) == nil && arr != nil {
			data["messages"], _ = json.Marshal([]any{})
		} else {
			var v any
			_ = json.Unmarshal(top, &v)
			return nil, nil, fmt.Errorf("Session attach result has a malformed messages payload: %s", jsonType(v))
		}
	}
	out, _ := json.Marshal(data)
	var lines []json.RawMessage
	if messages == nil || string(messages) == "null" {
		failed, _ := json.Marshal(map[string]any{"type": "session_snapshot_failed", "activeSessionId": activeSessionID, "snapshotId": id, "error": "Session worker did not provide a snapshot transcript"})
		return out, []json.RawMessage{failed}, nil
	}
	if msgs == nil {
		var v any
		_ = json.Unmarshal(messages, &v)
		failed, _ := json.Marshal(map[string]any{"type": "session_snapshot_failed", "activeSessionId": activeSessionID, "snapshotId": id, "error": fmt.Sprintf("Session snapshot has a malformed messages payload: %s", jsonType(v))})
		return out, []json.RawMessage{failed}, nil
	}
	begin, _ := json.Marshal(map[string]any{"type": "session_snapshot_begin", "activeSessionId": activeSessionID, "snapshotId": id, "snapshot": snap, "messageCount": count, "targetChunkBytes": SnapshotTargetChunkBytes, "purpose": purpose})
	lines = append(lines, begin)
	chunks := chunkSnapshotMessages(msgs, SnapshotTargetChunkBytes)
	for i, chunk := range chunks {
		b, _ := json.Marshal(map[string]any{"type": "session_snapshot_chunk", "activeSessionId": activeSessionID, "snapshotId": id, "index": i, "messages": chunk})
		lines = append(lines, b)
	}
	end, _ := json.Marshal(map[string]any{"type": "session_snapshot_end", "activeSessionId": activeSessionID, "snapshotId": id, "chunkCount": len(chunks), "lastEventSequence": json.RawMessage(data["lastEventSequence"]), "lastEventCursor": json.RawMessage(data["lastEventCursor"])})
	lines = append(lines, end)
	return out, lines, nil
}
func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	default:
		return "object"
	}
}
func chunkSnapshotMessages(messages []json.RawMessage, budget int) [][]json.RawMessage {
	var chunks [][]json.RawMessage
	var current []json.RawMessage
	size := 0
	for _, m := range messages {
		cost := compactSnapshotMessageSize(m)
		if len(current) > 0 {
			cost++
		}
		if len(current) > 0 && size+cost > budget {
			chunks = append(chunks, current)
			current = nil
			size = 0
		}
		current = append(current, m)
		size += cost
	}
	if len(current) > 0 {
		chunks = append(chunks, current)
	}
	return chunks
}

func compactSnapshotMessageSize(message json.RawMessage) int {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(message))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return len(message)
	}
	var compact bytes.Buffer
	encoder := json.NewEncoder(&compact)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return len(message)
	}
	return len(bytes.TrimSpace(compact.Bytes()))
}
