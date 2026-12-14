package daemon

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

type RPCResponseData struct {
	Present bool
	Value   any
}
type RPCCommand struct {
	ID      any
	HasID   bool
	Command string
	Payload map[string]any
}
type RPCParsedLine struct {
	Command    *RPCCommand
	ParseError map[string]any
}

func RPCSuccess(id any, hasID bool, command string, data RPCResponseData) map[string]any {
	out := map[string]any{"type": "response", "command": command, "success": true}
	if hasID {
		out["id"] = id
	}
	if data.Present {
		out["data"] = data.Value
	}
	return out
}
func RPCError(id any, hasID bool, command, message string) map[string]any {
	out := map[string]any{"type": "response", "command": command, "success": false, "error": message}
	if hasID {
		out["id"] = id
	}
	return out
}
func RPCParseLine(line string) RPCParsedLine {
	var rawLine json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &rawLine); err != nil {
		return RPCParsedLine{ParseError: RPCError(nil, false, "parse", fmt.Sprintf("Failed to parse command: %v", err))}
	}
	var decoded any
	decoder := json.NewDecoder(strings.NewReader(string(rawLine)))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return RPCParsedLine{ParseError: RPCError(nil, false, "parse", fmt.Sprintf("Failed to parse command: %v", err))}
	}
	payload, ok := decoded.(map[string]any)
	if !ok {
		return RPCParsedLine{ParseError: RPCError(nil, false, "parse", "Invalid command: expected an object with a string type")}
	}
	cmd, ok := payload["type"].(string)
	if !ok {
		return RPCParsedLine{ParseError: RPCError(nil, false, "parse", "Invalid command: expected an object with a string type")}
	}
	// Keep the opaque ID in its original JSON form. Decoding through float64
	// would change large integers, including those nested in an object ID.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return RPCParsedLine{ParseError: RPCError(nil, false, "parse", fmt.Sprintf("Failed to parse command: %v", err))}
	}
	rawID, has := raw["id"]
	if string(rawID) == "null" {
		has = false
	}
	var id any = rawID
	if stringID, ok := payload["id"].(string); ok {
		id = stringID
	}
	return RPCParsedLine{Command: &RPCCommand{ID: id, HasID: has, Command: cmd, Payload: payload}}
}

// RPCCommandImages mirrors the RPC prompt parser: incomplete entries and unknown attachment types are ignored.
func RPCCommandImages(payload map[string]any) []agent.ImageContent {
	items, ok := payload["images"].([]any)
	if !ok {
		return []agent.ImageContent{}
	}
	images := make([]agent.ImageContent, 0, len(items))
	for _, item := range items {
		image, ok := item.(map[string]any)
		if !ok {
			continue
		}
		kind, ok := image["type"].(string)
		if !ok || (kind != "image" && kind != "audio" && kind != "file") {
			continue
		}
		data, dataOK := image["data"].(string)
		mimeType, mimeOK := image["mimeType"].(string)
		if dataOK && mimeOK {
			attachment := agent.ImageContent{Data: data, MimeType: mimeType}
			if kind != "image" {
				attachment.Type = kind
			}
			if name, ok := image["name"].(string); ok && kind == "file" {
				attachment.Name = name
			}
			images = append(images, attachment)
		}
	}
	return images
}

// RPCCommandStreamingBehavior accepts only the two values understood by the RPC prompt path.
func RPCCommandStreamingBehavior(payload map[string]any) *core.StreamingBehavior {
	value, ok := payload["streamingBehavior"].(string)
	if !ok {
		return nil
	}
	var behavior core.StreamingBehavior
	switch value {
	case "steer":
		behavior = core.StreamingSteer
	case "followUp":
		behavior = core.StreamingFollowUp
	default:
		return nil
	}
	return &behavior
}
