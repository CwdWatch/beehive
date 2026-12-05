package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// rpcSessionCommand handles commands whose state is owned by the live in-process session.
// The bool reports whether this session-command surface recognized the request.
func rpcSessionCommand(ctx context.Context, state *RPCState, command RPCCommand) (map[string]any, bool) {
	_ = ctx
	name, payload := command.Command, command.Payload
	fail := func(message string) (map[string]any, bool) {
		return RPCError(command.ID, command.HasID, name, message), true
	}
	ok := func(data RPCResponseData) (map[string]any, bool) {
		return RPCSuccess(command.ID, command.HasID, name, data), true
	}
	if state == nil || state.Session == nil || state.Session.Handle() == nil || state.Session.Handle().Engine == nil {
		return fail("RPC session has no live engine")
	}
	handle := state.Session.Handle()
	engine := handle.Engine
	manager := engine.Session.Session
	switch name {
	case "get_fork_messages":
		rows := []any{}
		if err := manager.EnsureFullHistory(); err != nil {
			return fail(fmt.Sprintf("Cannot hydrate the session history: %v", err))
		}
		for _, entry := range manager.GetAllEntries() {
			if entry.Type == "message" {
				text, user := rpcUserEntryText(entry.Fields.Values["message"])
				if user && text != "" {
					rows = append(rows, map[string]any{"entryId": entry.ID, "text": text})
				}
			}
		}
		return ok(RPCResponseData{Present: true, Value: map[string]any{"messages": rows}})
	case "get_messages":
		messages := handle.Engine.Session.Agent.State().Messages
		return ok(RPCResponseData{Present: true, Value: map[string]any{"messages": messages}})
	case "get_last_assistant_text":
		messages := handle.Engine.Session.Agent.State().Messages
		for i := len(messages) - 1; i >= 0; i-- {
			b, _ := json.Marshal(messages[i])
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			if m["role"] != "assistant" {
				continue
			}
			var text strings.Builder
			if blocks, yes := m["content"].([]any); yes {
				for _, item := range blocks {
					if block, yes := item.(map[string]any); yes && block["type"] == "text" {
						if s, yes := block["text"].(string); yes {
							text.WriteString(s)
						}
					}
				}
			}
			return ok(RPCResponseData{Present: true, Value: map[string]any{"text": text.String()}})
		}
		return ok(RPCResponseData{Present: true, Value: map[string]any{"text": nil}})
	case "get_session_stats":
		file := manager.SessionFile()
		if file == "" {
			return fail("Cannot get session stats for an in-memory session")
		}
		store, err := OpenSessionFile(file)
		if err != nil {
			return fail(err.Error())
		}
		stats := SessionStats(store, &handle.Model.ContextWindow)
		return ok(RPCResponseData{Present: true, Value: stats})
	case "get_commands":
		entries := []any{}
		for _, template := range engine.PromptTemplates {
			item := map[string]any{"name": template.Name, "source": "prompt", "sourceInfo": template.SourceInfo}
			if template.ArgumentHint != nil {
				item["argumentHint"] = *template.ArgumentHint
			}
			if template.Description != "" {
				item["description"] = template.Description
			}
			entries = append(entries, item)
		}
		for _, skill := range engine.Skills {
			item := map[string]any{"name": "skill:" + skill.Name, "source": "skill", "sourceInfo": skill.SourceInfo}
			if skill.Description != "" {
				item["description"] = skill.Description
			}
			entries = append(entries, item)
		}
		return ok(RPCResponseData{Present: true, Value: map[string]any{"commands": entries}})
	case "list_schedules":
		return ok(RPCResponseData{Present: true, Value: map[string]any{"jobs": []any{}}})
	case "list_heartbeats":
		return ok(RPCResponseData{Present: true, Value: map[string]any{"heartbeats": []any{}}})
	case "get_heartbeat":
		return ok(RPCResponseData{Present: true, Value: map[string]any{"heartbeat": nil}})
	case "add_schedule", "cancel_schedule":
		return fail("Cron jobs require daemon mode")
	case "set_heartbeat", "update_heartbeat", "manage_heartbeat":
		return fail("Heartbeats require daemon mode")
	case "send_message", "agent_messages_status", "agent_messages_pause", "agent_messages_resume", "agent_messages_clear":
		return fail("Agent messaging requires daemon mode")
	case "unobserve", "abort_bash":
		return ok(RPCResponseData{})
	case "bash":
		return fail("Bash execution requires the session bash executor, which is not linked into the in-process RPC transport yet; the daemon-attached RPC transport serves it")
	default:
		return nil, false
	}
}

func rpcUserEntryText(message any) (string, bool) {
	b, err := json.Marshal(message)
	if err != nil {
		return "", false
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || m["role"] != "user" {
		return "", false
	}
	switch content := m["content"].(type) {
	case string:
		return content, true
	case []any:
		var out strings.Builder
		for _, v := range content {
			if block, ok := v.(map[string]any); ok && block["type"] == "text" {
				if text, ok := block["text"].(string); ok {
					out.WriteString(text)
				}
			}
		}
		return out.String(), true
	}
	return "", true
}
