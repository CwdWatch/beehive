package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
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
	if state == nil || state.Session == nil {
		return fail("RPC session has no live engine")
	}
	handle, releaseHandle := state.Session.HandleLease()
	if handle == nil || handle.Engine == nil {
		releaseHandle()
		return fail("RPC session has no live engine")
	}
	defer func() { releaseHandle() }()
	engine := handle.Engine
	manager := engine.Session.Session
	switch name {
	case "switch_session":
		path, pathOK := payload["sessionPath"].(string)
		if !pathOK {
			return fail("switch_session requires a sessionPath")
		}
		releaseHandle()
		releaseHandle = func() {}
		unlock := state.Session.ReplacementLease()
		err := state.Session.ReplaceLocked(ctx, RPCEngineRequest{Kind: "open", SessionPath: path})
		unlock()
		if err != nil {
			current, releaseCurrent := state.Session.HandleLease()
			engine := current.Engine
			releaseCurrent()
			resumeRPCQueuePump(state)
			kickRPCQueuePump(ctx, state, engine)
			return fail(err.Error())
		}
		current, releaseCurrent := state.Session.HandleLease()
		engine := current.Engine
		releaseCurrent()
		resumeRPCQueuePump(state)
		kickRPCQueuePump(ctx, state, engine)
		return ok(RPCResponseData{Present: true, Value: map[string]any{"cancelled": false}})
	case "observe":
		activeSessionID, _ := payload["activeSessionId"].(string)
		return fail("Unknown active session: " + activeSessionID)
	case "fork":
		entryID, entryOK := payload["entryId"].(string)
		if !entryOK {
			return fail("fork requires an entryId")
		}
		releaseHandle()
		releaseHandle = func() {}
		return rpcForkSession(ctx, state, command, entryID, false)
	case "clone":
		releaseHandle()
		releaseHandle = func() {}
		return rpcForkSession(ctx, state, command, "", true)
	case "set_session_name":
		nameValue, nameOK := payload["name"].(string)
		if !nameOK {
			return fail("set_session_name requires a name")
		}
		nameValue = strings.TrimSpace(nameValue)
		if nameValue == "" {
			return fail("Session name cannot be empty")
		}
		releaseHandle()
		releaseHandle = func() {}
		unlock := state.Session.ReplacementLease()
		current, releaseCurrent := state.Session.HandleLease()
		_, err := current.Engine.Session.Session.AppendSessionInfo(nameValue)
		releaseCurrent()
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
		if messages == nil {
			return ok(RPCResponseData{Present: true, Value: map[string]any{"messages": []any{}}})
		}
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
		stateSnapshot := engine.Session.Agent.State()
		messages := make([]json.RawMessage, 0, len(stateSnapshot.Messages))
		for _, message := range stateSnapshot.Messages {
			raw, err := json.Marshal(message)
			if err != nil {
				return fail(fmt.Sprintf("Cannot encode session message: %v", err))
			}
			messages = append(messages, raw)
		}
		return ok(RPCResponseData{Present: true, Value: rpcLiveSessionStats(manager, messages, handle.Model.ContextWindow)})
	case "get_commands":
		sourceInfo := func(info core.SourceInfo) map[string]any {
			return map[string]any{"path": info.Path, "source": info.Source, "scope": info.Scope, "origin": info.Origin, "baseDir": info.BaseDir}
		}
		entries := []any{}
		for _, template := range engine.PromptTemplates {
			item := map[string]any{"name": template.Name, "source": "prompt", "sourceInfo": sourceInfo(template.SourceInfo)}
			if template.ArgumentHint != nil {
				item["argumentHint"] = *template.ArgumentHint
			}
			if template.Description != "" {
				item["description"] = template.Description
			}
			entries = append(entries, item)
		}
		for _, skill := range engine.Skills {
			item := map[string]any{"name": "skill:" + skill.Name, "source": "skill", "sourceInfo": sourceInfo(skill.SourceInfo)}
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
		return fail("Unknown command: " + name)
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
		var texts []string
		for _, v := range content {
			if block, ok := v.(map[string]any); ok && block["type"] == "text" {
				if text, ok := block["text"].(string); ok {
					texts = append(texts, text)
				}
			}
		}
		return strings.Join(texts, " "), true
	}
	return "", true
}

func rpcForkSession(ctx context.Context, state *RPCState, command RPCCommand, entryID string, clone bool) (map[string]any, bool) {
	name := command.Command
	unlock := state.Session.ReplacementLease()
	defer unlock()
	handle, releaseHandle := state.Session.HandleLease()
	defer func() { releaseHandle() }()
	manager := handle.Engine.Session.Session
	if clone {
		leaf := manager.GetLeafID()
		if leaf == nil {
			return RPCError(command.ID, command.HasID, name, "Cannot clone session: no current entry selected"), true
		}
		entryID = *leaf
	}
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
		releaseHandle()
		releaseHandle = func() {}
		if err := state.Session.ReplaceLocked(ctx, RPCEngineRequest{Kind: "open", SessionPath: forkedPath}); err != nil {
			current, releaseCurrent := state.Session.HandleLease()
			engine := current.Engine
			releaseCurrent()
			resumeRPCQueuePump(state)
			kickRPCQueuePump(ctx, state, engine)
			return RPCError(command.ID, command.HasID, name, err.Error()), true
		}
		current, releaseCurrent := state.Session.HandleLease()
		engine := current.Engine
		releaseCurrent()
		resumeRPCQueuePump(state)
		kickRPCQueuePump(ctx, state, engine)
	} else {
		state.SessionOps.Lock()
		defer state.SessionOps.Unlock()
		entries := []*types.FileEntry(nil)
		if leaf != nil {
			entries = manager.GetBranch(leaf)
		}
		if err := handle.Engine.Session.Agent.WaitForIdle(ctx); err != nil {
			return RPCError(command.ID, command.HasID, name, err.Error()), true
		}
		handle.Engine.Session.DiscardCompactAutoRefine()
		branch := make([]types.FileEntry, 0, len(entries))
		for _, entry := range entries {
			if entry != nil {
				branch = append(branch, *entry)
			}
		}
		if err := handle.Engine.Session.RebuildBranchContext(branch); err != nil {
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
	handle, releaseHandle := state.Session.HandleLease()
	defer releaseHandle()
	manager := handle.Engine.Session.Session
	file := manager.GetSessionFile()
	if file == nil {
		return RPCError(command.ID, command.HasID, command.Command, "Cannot export an in-memory session"), true
	}
	if err := manager.EnsureFullHistory(); err != nil {
		return RPCError(command.ID, command.HasID, command.Command, fmt.Sprintf("Cannot hydrate the session history: %v", err)), true
	}
	header := json.RawMessage("null")
	allEntries := manager.GetAllEntries()
	entries := make([]json.RawMessage, 0, len(allEntries))
	for _, entry := range allEntries {
		raw, err := json.Marshal(entry)
		if err != nil {
			return RPCError(command.ID, command.HasID, command.Command, err.Error()), true
		}
		if entry.Type == "session" && !entry.Unknown {
			header = raw
			continue
		}
		entries = append(entries, raw)
	}
	tools := handle.Engine.Session.ExportTools()
	systemPrompt := handle.Engine.Session.TryEditedSystemPrompt()
	if systemPrompt == nil {
		systemPrompt = &handle.Engine.SystemPrompt
	}
	data := core.SessionExportData{Header: header, Entries: entries, LeafID: manager.GetLeafID(), SystemPrompt: systemPrompt, Tools: tools}
	var outputPath *string
	if output, ok := command.Payload["outputPath"].(string); ok {
		if !filepath.IsAbs(output) {
			output = filepath.Join(manager.CWD(), output)
		}
		outputPath = &output
	}
	path, err := core.ExportSessionToHTML(data, *file, outputPath)
	if err != nil {
		return RPCError(command.ID, command.HasID, command.Command, err.Error()), true
	}
	return RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{Present: true, Value: map[string]any{"path": path}}), true
}

type rpcSessionStats map[string]any

func (stats rpcSessionStats) MarshalJSON() ([]byte, error) {
	tokens := stats["tokens"].(map[string]uint64)
	ordered := struct {
		SessionFile       any `json:"sessionFile"`
		SessionID         any `json:"sessionId"`
		UserMessages      any `json:"userMessages"`
		AssistantMessages any `json:"assistantMessages"`
		ToolCalls         any `json:"toolCalls"`
		ToolResults       any `json:"toolResults"`
		TotalMessages     any `json:"totalMessages"`
		Tokens            any `json:"tokens"`
		Cost              any `json:"cost"`
		ContextUsage      any `json:"contextUsage,omitempty"`
	}{
		SessionFile: stats["sessionFile"], SessionID: stats["sessionId"],
		UserMessages: stats["userMessages"], AssistantMessages: stats["assistantMessages"],
		ToolCalls: stats["toolCalls"], ToolResults: stats["toolResults"], TotalMessages: stats["totalMessages"],
		Tokens: struct {
			Input      uint64 `json:"input"`
			Output     uint64 `json:"output"`
			CacheRead  uint64 `json:"cacheRead"`
			CacheWrite uint64 `json:"cacheWrite"`
			Total      uint64 `json:"total"`
		}{tokens["input"], tokens["output"], tokens["cacheRead"], tokens["cacheWrite"], tokens["total"]},
		Cost: stats["cost"],
	}
	if usage, ok := stats["contextUsage"].(map[string]any); ok {
		percent := usage["percent"].(float64)
		var encoded any
		if !math.IsInf(percent, 0) && !math.IsNaN(percent) {
			value := strconv.FormatFloat(percent, 'g', -1, 64)
			if !strings.ContainsAny(value, ".eE") {
				value += ".0"
			}
			encoded = json.Number(value)
		}
		ordered.ContextUsage = struct {
			Tokens        any `json:"tokens"`
			ContextWindow any `json:"contextWindow"`
			Percent       any `json:"percent"`
		}{usage["tokens"], usage["contextWindow"], encoded}
	}
	return json.Marshal(ordered)
}

// rpcLiveSessionStats mirrors Rust's get_session_stats: role counts come from the
// current agent context, while token/cost totals come from the active persisted branch.
func rpcLiveSessionStats(manager *core.SessionManager, messages []json.RawMessage, contextWindow uint64) rpcSessionStats {
	counts := map[string]uint64{"userMessages": 0, "assistantMessages": 0, "toolCalls": 0, "toolResults": 0}
	for _, raw := range messages {
		var message map[string]json.RawMessage
		if json.Unmarshal(raw, &message) != nil {
			continue
		}
		var role string
		_ = json.Unmarshal(message["role"], &role)
		switch role {
		case "user":
			counts["userMessages"]++
		case "assistant":
			counts["assistantMessages"]++
			var blocks []map[string]json.RawMessage
			if json.Unmarshal(message["content"], &blocks) == nil {
				for _, block := range blocks {
					var typ string
					_ = json.Unmarshal(block["type"], &typ)
					if typ == "toolCall" {
						counts["toolCalls"]++
					}
				}
			}
		case "toolResult":
			counts["toolResults"]++
		}
	}
	branch := rpcCoreEntriesPointers(manager.GetBranch(nil))
	all := branch
	if manager.ErrorIfWindowed() == nil {
		all = rpcCoreEntries(manager.GetAllEntries())
	}
	_, spend := ComputeOwnAndTotalUsage(branch, all)
	sessionFile := any(nil)
	if file := manager.GetSessionFile(); file != nil {
		sessionFile = *file
	}
	var cost any = spend.Cost.Total
	if math.IsInf(spend.Cost.Total, 0) || math.IsNaN(spend.Cost.Total) {
		cost = nil
	} else if math.Trunc(spend.Cost.Total) == spend.Cost.Total {
		encoded := strconv.FormatFloat(spend.Cost.Total, 'g', -1, 64)
		if !strings.ContainsAny(encoded, ".eE") {
			encoded += ".0"
		}
		cost = json.Number(encoded)
	}
	result := rpcSessionStats{"sessionFile": sessionFile, "sessionId": manager.GetSessionID(), "userMessages": counts["userMessages"], "assistantMessages": counts["assistantMessages"], "toolCalls": counts["toolCalls"], "toolResults": counts["toolResults"], "totalMessages": counts["userMessages"] + counts["assistantMessages"], "tokens": map[string]uint64{"input": spend.Input, "output": spend.Output, "cacheRead": spend.CacheRead, "cacheWrite": spend.CacheWrite, "total": spend.Input + spend.Output + spend.CacheRead + spend.CacheWrite}, "cost": cost}
	if contextWindow > 0 {
		anchor := -1
		var usage json.RawMessage
		for i, raw := range messages {
			if valid := types.ValidAssistantUsage(raw); len(valid) > 0 {
				anchor = i
				usage = valid
			}
		}
		var tokens uint64
		start := 0
		if anchor >= 0 {
			tokens = types.CalculateContextTokens(usage)
			start = anchor + 1
		}
		for _, raw := range messages[start:] {
			tokens += types.EstimateTokens(raw)
		}
		result["contextUsage"] = map[string]any{"tokens": tokens, "contextWindow": contextWindow, "percent": float64(tokens) / float64(contextWindow) * 100}
	}
	return result
}

func rpcCoreEntries(entries []types.FileEntry) []SessionEntry {
	out := make([]SessionEntry, 0, len(entries))
	for _, entry := range entries {
		fields := make(map[string]any, len(entry.Fields.Values))
		for key, raw := range entry.Fields.Values {
			fields[key] = json.RawMessage(append([]byte(nil), raw...))
		}
		out = append(out, SessionEntry{Type: entry.Type, ID: entry.ID, Fields: fields})
	}
	return out
}
func rpcCoreEntriesPointers(entries []*types.FileEntry) []SessionEntry {
	out := make([]SessionEntry, 0, len(entries))
	for _, entry := range entries {
		if entry != nil {
			out = append(out, rpcCoreEntries([]types.FileEntry{*entry})...)
		}
	}
	return out
}
