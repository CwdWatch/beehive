package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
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
	case "switch_session":
		path, pathOK := payload["sessionPath"].(string)
		if !pathOK {
			return fail("switch_session requires a sessionPath")
		}
		unlock := state.Session.ReplacementLease()
		err := state.Session.ReplaceLocked(ctx, RPCEngineRequest{Kind: "open", SessionPath: path})
		unlock()
		if err != nil {
			return fail(err.Error())
		}
		return ok(RPCResponseData{Present: true, Value: map[string]any{"cancelled": false}})
	case "fork":
		entryID, entryOK := payload["entryId"].(string)
		if !entryOK {
			return fail("fork requires an entryId")
		}
		return rpcForkSession(ctx, state, command, entryID, false)
	case "clone":
		leaf := manager.GetLeafID()
		if leaf == nil {
			return fail("Cannot clone session: no current entry selected")
		}
		return rpcForkSession(ctx, state, command, *leaf, true)
	case "set_session_name":
		nameValue, ok := payload["name"].(string)
		if !ok {
			return fail("set_session_name requires a name")
		}
		nameValue = strings.TrimSpace(nameValue)
		if nameValue == "" {
			return fail("Session name cannot be empty")
		}
		unlock := state.Session.ReplacementLease()
		_, err := manager.AppendSessionInfo(nameValue)
		if err != nil {
			unlock()
			return fail(err.Error())
		}
		state.Session.WriteConnectionOutput(map[string]any{"type": "session_info_changed", "name": nameValue})
		unlock()
		return ok(RPCResponseData{})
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
	case "export_html":
		return rpcExportSession(ctx, state, command)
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

func rpcForkSession(ctx context.Context, state *RPCState, command RPCCommand, entryID string, clone bool) (map[string]any, bool) {
	name := command.Command
	handle := state.Session.Handle()
	manager := handle.Engine.Session.Session
	unlock := state.Session.ReplacementLease()
	defer unlock()
	if err := manager.EnsureFullHistory(); err != nil {
		return RPCError(command.ID, command.HasID, name, fmt.Sprintf("Cannot hydrate the session history: %v", err)), true
	}
	target := manager.GetEntryByID(entryID)
	if target == nil {
		return RPCError(command.ID, command.HasID, name, "Invalid entry ID for forking"), true
	}
	var leaf *string
	var selected *string
	if clone {
		v := entryID
		leaf = &v
	} else {
		text, isUser := rpcUserEntryText(target.Fields.Values["message"])
		if target.Type != "message" || !isUser {
			return RPCError(command.ID, command.HasID, name, "Invalid entry ID for forking"), true
		}
		selected = &text
		leaf = target.ParentID
	}
	if manager.Persist() && manager.GetSessionFile() != nil {
		path := *manager.GetSessionFile()
		store, err := OpenSessionFile(path)
		if err != nil {
			return RPCError(command.ID, command.HasID, name, err.Error()), true
		}
		dir := manager.GetSessionDir()
		var forkedPath string
		if leaf != nil {
			forked, err := store.CreateBranchedFile(*leaf, dir)
			if err != nil {
				return RPCError(command.ID, command.HasID, name, err.Error()), true
			}
			forkedPath = forked.Path
		} else {
			prepared, _, err := PrepareSessionFork(store, entryID, "before", dir)
			if err != nil {
				return RPCError(command.ID, command.HasID, name, err.Error()), true
			}
			forkedPath = prepared.Path
		}
		if err := state.Session.ReplaceLocked(ctx, RPCEngineRequest{Kind: "open", SessionPath: forkedPath}); err != nil {
			return RPCError(command.ID, command.HasID, name, err.Error()), true
		}
	} else {
		entries := manager.GetBranch(leaf)
		if err := handle.Engine.Session.RebuildBranchContext(entries); err != nil {
			return RPCError(command.ID, command.HasID, name, err.Error()), true
		}
	}
	data := map[string]any{"cancelled": false}
	if selected != nil && !clone {
		data["text"] = *selected
	}
	return RPCSuccess(command.ID, command.HasID, name, RPCResponseData{Present: true, Value: data}), true
}

func rpcExportSession(ctx context.Context, state *RPCState, command RPCCommand) (map[string]any, bool) {
	_ = ctx
	manager := state.Session.Handle().Engine.Session.Session
	file := manager.GetSessionFile()
	if file == nil {
		return RPCError(command.ID, command.HasID, command.Command, "Cannot export an in-memory session"), true
	}
	output, _ := command.Payload["outputPath"].(string)
	var outputPath *string
	if output != "" {
		if !filepath.IsAbs(output) {
			output = filepath.Join(manager.CWD(), output)
		}
		outputPath = &output
	}
	// The Go core renderer requires bundled assets and a resolved theme. This RPC transport has no asset/theme provider.
	return RPCError(command.ID, command.HasID, command.Command, "Session HTML export assets and theme are not configured for the in-process RPC transport"), true
}
