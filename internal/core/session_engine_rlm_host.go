package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"weak"

	"github.com/csmoke66/beehive/internal/agent"
)

const RlmProgressNoteMaxLength = 512
const RlmProgressNoteMinIntervalMS uint64 = 10_000
const rlmCollectMaxTimeoutMS uint64 = 2_147_483_647
const DefaultRlmMaxDepth uint32 = 2

type RlmSpawnHandle struct {
	RlmChildID string `json:"rlm_child_id"`
	Name       string `json:"name"`
	SessionDir string `json:"session_dir"`
	Model      string `json:"model"`
}

type RlmCreateSessionHandle struct {
	ActiveSessionID string `json:"active_session_id"`
	SessionID       string `json:"session_id"`
	Name            string `json:"name"`
	SessionFile     string `json:"session_file"`
	Model           string `json:"model"`
}

type RlmSubagentEntry struct {
	RlmChildID       string               `json:"rlm_child_id"`
	ActiveSessionID  *string              `json:"active_session_id,omitempty"`
	SessionID        *string              `json:"session_id,omitempty"`
	SessionName      string               `json:"session_name"`
	SessionDir       string               `json:"session_dir"`
	Status           string               `json:"status"`
	Activity         *RlmSubagentActivity `json:"activity,omitempty"`
	ToolUseCount     *uint64              `json:"tool_use_count,omitempty"`
	DurationMS       *uint64              `json:"duration_ms,omitempty"`
	AnswerPreview    *string              `json:"answer_preview,omitempty"`
	RepliedSinceTask *bool                `json:"replied_since_task,omitempty"`
	ProgressNote     *string              `json:"progress_note,omitempty"`
	Label            *string              `json:"label,omitempty"`
	LastActivityAt   *uint64              `json:"last_activity_at,omitempty"`
	ActivityStaleMS  *uint64              `json:"activity_stale_ms,omitempty"`
}

type RlmSubagentActivity struct {
	Kind     string  `json:"kind"`
	ToolName *string `json:"tool_name,omitempty"`
}

type RlmDeleteSubagentResult struct {
	Subagent RlmSubagentEntry `json:"subagent"`
	Outcome  *string          `json:"outcome,omitempty"`
}

type RlmChildResult struct {
	RlmChildID       string  `json:"rlm_child_id"`
	SessionName      *string `json:"session_name,omitempty"`
	SessionDir       *string `json:"session_dir,omitempty"`
	Status           string  `json:"status"`
	Settled          bool    `json:"settled"`
	AnswerPreview    *string `json:"answer_preview,omitempty"`
	AnswerText       *string `json:"answer_text,omitempty"`
	Error            *string `json:"error,omitempty"`
	DurationMS       *uint64 `json:"duration_ms,omitempty"`
	ToolUseCount     *uint64 `json:"tool_use_count,omitempty"`
	RepliedSinceTask *bool   `json:"replied_since_task,omitempty"`
}

type RlmFactoryTag struct {
	RunID   string `json:"runId"`
	SpecID  string `json:"specId"`
	StateID string `json:"stateId"`
}

type RlmSpawnRequest struct {
	Prompt             string
	Name               *string
	Model              *string
	Thinking           *string
	CWD                *string
	SpawnedByRequestID *string
	Factory            *RlmFactoryTag
}

type RlmCreateSessionRequest struct {
	Prompt   string
	Name     *string
	Model    *string
	Thinking *string
	CWD      *string
}

type RlmSubagentHost interface {
	ModelDiscoveryCatalog() ([]RlmModelInfo, bool, error)
	Spawn(RlmSpawnRequest) (RlmSpawnHandle, error)
	CreateSession(RlmCreateSessionRequest) (RlmCreateSessionHandle, error)
	ListSubagents() ([]RlmSubagentEntry, error)
	DeleteSubagent(string) (RlmDeleteSubagentResult, error)
	Collect([]string, uint64) ([]RlmChildResult, error)
	Rename(string, *string) (string, error)
	SessionMessages(int64, uint64, []string) (json.RawMessage, error)
}

type NoRlmChildren struct{ session *SessionManager }

func NewNoRlmChildren(session *SessionManager) *NoRlmChildren {
	return &NoRlmChildren{session: session}
}
func (*NoRlmChildren) ModelDiscoveryCatalog() ([]RlmModelInfo, bool, error) { return nil, false, nil }
func (*NoRlmChildren) Spawn(RlmSpawnRequest) (RlmSpawnHandle, error) {
	return RlmSpawnHandle{}, errors.New("rlm.spawn requires a daemon-backed session: this session has no RLM child runtime")
}
func (*NoRlmChildren) CreateSession(RlmCreateSessionRequest) (RlmCreateSessionHandle, error) {
	return RlmCreateSessionHandle{}, rlmCreateSessionDaemonlessError()
}
func (*NoRlmChildren) ListSubagents() ([]RlmSubagentEntry, error) { return []RlmSubagentEntry{}, nil }
func (*NoRlmChildren) DeleteSubagent(target string) (RlmDeleteSubagentResult, error) {
	return RlmDeleteSubagentResult{}, fmt.Errorf("No direct RLM subagent matches %q in the current parent session", target)
}
func (*NoRlmChildren) Collect(targets []string, _ uint64) ([]RlmChildResult, error) {
	return noChildrenCollect(targets)
}
func (h *NoRlmChildren) Rename(name string, sessionID *string) (string, error) {
	if sessionID != nil {
		return "", errors.New("rlm.rename with session_id requires a daemon-backed session")
	}
	if h.session == nil {
		return "", errors.New("no session available for self-rename")
	}
	if _, err := h.session.AppendSessionInfo(name); err != nil {
		return "", err
	}
	return name, nil
}
func (*NoRlmChildren) SessionMessages(int64, uint64, []string) (json.RawMessage, error) {
	return nil, errors.New("rlm.session.messages requires a daemon-backed session")
}

func noChildrenCollect(targets []string) ([]RlmChildResult, error) {
	if len(targets) != 0 {
		return nil, fmt.Errorf("No direct RLM child matches %q in the current parent session", targets[0])
	}
	return []RlmChildResult{}, nil
}

func RlmDepthLimitError(depth, maxDepth uint32) error {
	return fmt.Errorf("RLM recursion depth limit reached (RLM_DEPTH=%d, RLM_MAX_DEPTH=%d)", depth, maxDepth)
}
func SpawnNameUnavailableError(name string, depth uint32) error {
	return fmt.Errorf("Agent name %q is unavailable: an agent of that name already exists at depth %d under this parent", name, depth)
}
func rlmCreateSessionDaemonlessError() error {
	return errors.New("rlm.create_session requires a daemon-backed depth-0 session")
}

func RlmChildSessionDir(agentDir string, parentSessionID *string, childID string) (string, error) {
	base := filepath.Join(os.TempDir(), "beehive-rlm-"+childID)
	if parentSessionID != nil {
		base = filepath.Join(agentDir, "session-artifacts", *parentSessionID, childID)
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", fmt.Errorf("create RLM child session dir %s: %w", base, err)
	}
	return base, nil
}

func PersistedRlmMaxDepth(path *string) *uint64 {
	if path == nil {
		return nil
	}
	content, err := os.ReadFile(*path)
	if err != nil {
		return nil
	}
	rows := strings.Split(string(content), "\n")
	for i := len(rows) - 1; i >= 0; i-- {
		line := rows[i]
		if !strings.Contains(line, "rlm_max_depth_state") && !strings.Contains(line, "\\u") {
			continue
		}
		depth := rlmMaxDepthRow(line)
		if depth != nil {
			return depth
		}
	}
	return nil
}

func rlmMaxDepthRow(line string) *uint64 {
	var row map[string]json.RawMessage
	if json.Unmarshal([]byte(strings.TrimSpace(line)), &row) != nil {
		return nil
	}
	var typ, customType string
	if json.Unmarshal(row["type"], &typ) != nil || typ != "custom" || json.Unmarshal(row["customType"], &customType) != nil || customType != "rlm_max_depth_state" {
		return nil
	}
	var data map[string]json.RawMessage
	if json.Unmarshal(row["data"], &data) != nil {
		return nil
	}
	var depth uint64
	if json.Unmarshal(data["maxDepth"], &depth) != nil {
		return nil
	}
	return &depth
}

// ResolveRlmMaxDepth reports the subagent depth limit for display. A saved session always gets the
// limit of its root session (EffectiveRlmMaxDepth); inherited only covers unsaved sessions.
func ResolveRlmMaxDepth(sessionFile *string, inherited *uint32, cwd, agentDir string) (uint64, string) {
	if sessionFile != nil && *sessionFile != "" {
		return EffectiveRlmMaxDepth(*sessionFile, cwd, agentDir)
	}
	if inherited != nil {
		return uint64(*inherited), "inherited"
	}
	return configuredRlmMaxDepth(cwd, agentDir)
}

// EffectiveRlmMaxDepth is the one source of truth for the subagent depth limit: the limit set on
// the root session of sessionFile's family, read from disk each time. Subagents never carry their
// own copy, so no launch, restart, or wake path can lose or raise it.
func EffectiveRlmMaxDepth(sessionFile, cwd, agentDir string) (uint64, string) {
	root := sessionFile
	for seen := 0; seen < 64; seen++ {
		parent := parentSessionPath(&root)
		if parent == nil {
			break
		}
		root = *parent
	}
	if depth := PersistedRlmMaxDepth(&root); depth != nil {
		if root == sessionFile {
			return *depth, "chat"
		}
		return *depth, "inherited"
	}
	return configuredRlmMaxDepth(cwd, agentDir)
}

func configuredRlmMaxDepth(cwd, agentDir string) (uint64, string) {
	if depth := CreateSettingsManager(cwd, agentDir).GetRlmMaxDepth(); depth != nil {
		return *depth, "global"
	}
	if value := os.Getenv("RLM_MAX_DEPTH"); value != "" {
		depth, err := strconv.ParseUint(value, 10, 64)
		if err == nil && depth >= 1 {
			return depth, "env"
		}
	}
	return uint64(DefaultRlmMaxDepth), "default"
}

type RlmProgressNoteResult struct {
	Accepted     bool    `json:"accepted"`
	RetryAfterMS *uint64 `json:"retry_after_ms,omitempty"`
}
type RlmProgressNotes struct {
	mu     sync.Mutex
	lastAt time.Time
	latest *RlmProgressNote
}
type RlmProgressNote struct {
	Message   string
	Timestamp uint64
}

func (n *RlmProgressNotes) Note(message string, nowMS uint64) RlmProgressNoteResult {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.lastAt.IsZero() {
		elapsed := uint64(time.Since(n.lastAt).Milliseconds())
		if elapsed < RlmProgressNoteMinIntervalMS {
			retry := RlmProgressNoteMinIntervalMS - elapsed
			return RlmProgressNoteResult{RetryAfterMS: &retry}
		}
	}
	n.lastAt = time.Now()
	n.latest = &RlmProgressNote{Message: message, Timestamp: nowMS}
	return RlmProgressNoteResult{Accepted: true}
}
func (n *RlmProgressNotes) LatestNote() *RlmProgressNote {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.latest == nil {
		return nil
	}
	copy := *n.latest
	return &copy
}
func (n *RlmProgressNotes) Clear()   { n.mu.Lock(); defer n.mu.Unlock(); n.latest = nil }
func UTF16Length(message string) int { return len(utf16.Encode([]rune(message))) }

type RlmProgressNoteEmit func(string, uint64)

type semanticSpawnRecorder interface{ LastTurnRequestID() *string }

type SemanticSpawnAnchor struct {
	Agent    weak.Pointer[agent.Agent]
	Recorder semanticSpawnRecorder
}

type SemanticSpawnAnchors struct {
	mu     sync.Mutex
	anchor *SemanticSpawnAnchor
}

func (anchors *SemanticSpawnAnchors) Set(anchor SemanticSpawnAnchor) {
	anchors.mu.Lock()
	if anchors.anchor == nil {
		copy := anchor
		anchors.anchor = &copy
	}
	anchors.mu.Unlock()
}

func (anchors *SemanticSpawnAnchors) Load() *SemanticSpawnAnchor {
	anchors.mu.Lock()
	defer anchors.mu.Unlock()
	if anchors.anchor == nil {
		return nil
	}
	copy := *anchors.anchor
	return &copy
}

type RlmHostBridge struct {
	registry      *ModelRegistry
	Notes         *RlmProgressNotes
	Usage         *RlmChildUsageAttributions
	SemanticSpawn *SemanticSpawnAnchors
	noteEmit      RlmProgressNoteEmit
	host          RlmSubagentHost
}

func NewRlmHostBridge(registry *ModelRegistry, host RlmSubagentHost, usage *RlmChildUsageAttributions, noteEmit RlmProgressNoteEmit) *RlmHostBridge {
	return &RlmHostBridge{registry: registry, Notes: &RlmProgressNotes{}, Usage: usage, SemanticSpawn: &SemanticSpawnAnchors{}, noteEmit: noteEmit, host: host}
}
func RegisterRlmHostHandlers(handlers *HostRequestHandlers, bridge *RlmHostBridge) {
	if handlers == nil || bridge == nil {
		return
	}
	registerRlmFindModels(handlers, bridge)
	registerRlmProgressNote(handlers, bridge)
	registerRlmRun(handlers, bridge)
	registerRlmCreateSession(handlers, bridge)
	registerRlmListSubagents(handlers, bridge)
	registerRlmDeleteSubagent(handlers, bridge)
	registerRlmCollect(handlers, bridge)
	registerRlmRename(handlers, bridge)
	registerRlmSessionMessages(handlers, bridge)
}

func registerRlmFindModels(handlers *HostRequestHandlers, bridge *RlmHostBridge) {
	handlers.Register("rlm.find_models", func(payload HostRequestPayload) (json.RawMessage, error) {
		data, err := decodeRlmObject(payload.Data)
		if err != nil {
			return nil, err
		}
		query, ok, err := optionalRawString(data["query"])
		if err != nil || !ok {
			return nil, errors.New("rlm.find_models query must be a string")
		}
		limit := uint64(DefaultRLMModelSearchLimit)
		if raw, exists := data["limit"]; exists && !isRlmNull(raw) {
			if json.Unmarshal(raw, &limit) != nil || limit < 1 || limit > MaxRLMModelSearchLimit {
				return nil, fmt.Errorf("rlm.find_models limit must be an integer from 1 to %d", MaxRLMModelSearchLimit)
			}
		}
		models, provided, err := bridge.host.ModelDiscoveryCatalog()
		if err != nil {
			return nil, err
		}
		if !provided {
			models = make([]RlmModelInfo, 0)
			if bridge.registry != nil {
				for _, model := range bridge.registry.GetRlmSearchableModels() {
					models = append(models, RlmModelInfo{Provider: model.Provider, ID: model.ID, Name: model.Name})
				}
			}
		}
		return marshalRlmResponse(map[string]any{"models": FindRlmModelMatches(query, models, int(limit))})
	})
}

func registerRlmProgressNote(handlers *HostRequestHandlers, bridge *RlmHostBridge) {
	handlers.Register("rlm.progress.note", func(payload HostRequestPayload) (json.RawMessage, error) {
		data, err := decodeRlmObject(payload.Data)
		if err != nil {
			return nil, err
		}
		raw, ok, err := optionalRawString(data["message"])
		if err != nil || !ok {
			return nil, errors.New("rlm.progress.note message must be a non-empty string")
		}
		message := strings.TrimSpace(raw)
		if message == "" {
			return nil, errors.New("rlm.progress.note message must be a non-empty string")
		}
		if UTF16Length(message) > RlmProgressNoteMaxLength {
			return nil, fmt.Errorf("rlm.progress.note message must be at most %d characters", RlmProgressNoteMaxLength)
		}
		nowMS := uint64(time.Now().UnixMilli())
		outcome := bridge.Notes.Note(message, nowMS)
		if outcome.Accepted && bridge.noteEmit != nil {
			bridge.noteEmit(message, nowMS)
		}
		return marshalRlmResponse(outcome)
	})
}

func registerRlmRun(handlers *HostRequestHandlers, bridge *RlmHostBridge) {
	handlers.Register("rlm.run", func(payload HostRequestPayload) (json.RawMessage, error) {
		data, err := decodeRlmObject(payload.Data)
		if err != nil {
			return nil, err
		}
		prompt, ok, err := optionalRawString(data["prompt"])
		if err != nil || !ok {
			return nil, errors.New("rlm.spawn prompt must be a string")
		}
		request, err := spawnRequestFromPayload(prompt, payload.Data)
		if err != nil {
			return nil, err
		}
		anchor := bridge.SemanticSpawn.Load()
		if anchor != nil {
			spawnAgent := anchor.Agent.Value()
			if spawnAgent != nil && spawnAgent.State().IsStreaming && anchor.Recorder != nil {
				request.SpawnedByRequestID = anchor.Recorder.LastTurnRequestID()
			}
		}
		handle, err := bridge.host.Spawn(request)
		if err != nil {
			return nil, err
		}
		if bridge.Usage != nil {
			if err := bridge.Usage.RegisterSpawn(context.Background(), handle.RlmChildID); err != nil {
				return nil, err
			}
		}
		return marshalRlmResponse(handle)
	})
}

func spawnRequestFromPayload(prompt string, raw json.RawMessage) (RlmSpawnRequest, error) {
	const operation = "rlm.spawn"
	kwargs := KwargsFromPayload(raw)
	if err := rejectUnsupportedRlmKwargs(kwargs, operation, "name", "model", "thinking", "cwd", "factory"); err != nil {
		return RlmSpawnRequest{}, err
	}
	name, model, thinking, err := subagentIdentityKwargs(kwargs, operation)
	if err != nil {
		return RlmSpawnRequest{}, err
	}
	cwd, err := cwdRlmKwarg(kwargs, operation)
	if err != nil {
		return RlmSpawnRequest{}, err
	}
	var factory *RlmFactoryTag
	if value, exists := kwargs["factory"]; exists && !isRlmNull(value) {
		factoryFields, err := decodeRlmObject(value)
		if err != nil {
			return RlmSpawnRequest{}, errors.New("rlm.spawn factory must be an object with string runId, specId, and stateId")
		}
		tag := RlmFactoryTag{}
		fields := []struct {
			key    string
			target *string
		}{{"runId", &tag.RunID}, {"specId", &tag.SpecID}, {"stateId", &tag.StateID}}
		for _, field := range fields {
			raw, ok := factoryFields[field.key]
			if !ok || json.Unmarshal(raw, field.target) != nil {
				return RlmSpawnRequest{}, errors.New("rlm.spawn factory must be an object with string runId, specId, and stateId")
			}
		}
		factory = &tag
	}
	return RlmSpawnRequest{Prompt: prompt, Name: name, Model: model, Thinking: thinking, CWD: cwd, Factory: factory}, nil
}

func subagentIdentityKwargs(kwargs map[string]json.RawMessage, operation string) (*string, *string, *string, error) {
	name, err := optionalStringKwarg(kwargs, "name", operation)
	if err != nil {
		return nil, nil, nil, err
	}
	name, err = NormalizeRequestedRlmSubagentSessionName(name, operation)
	if err != nil {
		return nil, nil, nil, err
	}
	if name != nil {
		if _, err := AssertDirectAgentMessageTarget(*name); err != nil {
			return nil, nil, nil, err
		}
	}
	model, err := optionalStringKwarg(kwargs, "model", operation)
	if err != nil {
		return nil, nil, nil, err
	}
	model, err = NormalizeRequestedRlmSubagentModel(model, operation)
	if err != nil {
		return nil, nil, nil, err
	}
	thinking, err := optionalStringKwarg(kwargs, "thinking", operation)
	if err != nil {
		return nil, nil, nil, err
	}
	thinking, err = NormalizeRequestedRlmSubagentThinkingLevel(thinking, operation)
	if err != nil {
		return nil, nil, nil, err
	}
	return name, model, thinking, nil
}

func registerRlmCreateSession(handlers *HostRequestHandlers, bridge *RlmHostBridge) {
	handlers.Register("rlm.create_session", func(payload HostRequestPayload) (json.RawMessage, error) {
		data, err := decodeRlmObject(payload.Data)
		if err != nil {
			return nil, err
		}
		prompt, ok, err := optionalRawString(data["prompt"])
		if err != nil || !ok {
			return nil, errors.New("rlm.create_session prompt must be a string")
		}
		if strings.TrimSpace(prompt) == "" {
			return nil, errors.New("rlm.create_session prompt must not be empty")
		}
		kwargs := KwargsFromPayload(payload.Data)
		const operation = "rlm.create_session"
		if err := rejectUnsupportedRlmKwargs(kwargs, operation, "name", "model", "thinking", "cwd"); err != nil {
			return nil, err
		}
		name, model, thinking, err := subagentIdentityKwargs(kwargs, operation)
		if err != nil {
			return nil, err
		}
		cwd, err := cwdRlmKwarg(kwargs, operation)
		if err != nil {
			return nil, err
		}
		handle, err := bridge.host.CreateSession(RlmCreateSessionRequest{Prompt: prompt, Name: name, Model: model, Thinking: thinking, CWD: cwd})
		if err != nil {
			return nil, err
		}
		return marshalRlmResponse(handle)
	})
}

func registerRlmListSubagents(handlers *HostRequestHandlers, bridge *RlmHostBridge) {
	handlers.Register("rlm.list_subagents", func(HostRequestPayload) (json.RawMessage, error) {
		rows, err := bridge.host.ListSubagents()
		if err != nil {
			return nil, err
		}
		return marshalRlmResponse(map[string]any{"subagents": rows})
	})
}
func registerRlmDeleteSubagent(handlers *HostRequestHandlers, bridge *RlmHostBridge) {
	handlers.Register("rlm.delete_subagent", func(payload HostRequestPayload) (json.RawMessage, error) {
		data, err := decodeRlmObject(payload.Data)
		if err != nil {
			return nil, err
		}
		target, ok, err := optionalRawString(data["target"])
		if err != nil || !ok || strings.TrimSpace(target) == "" {
			return nil, errors.New("rlm.delete_subagent target must be a non-empty string")
		}
		result, err := bridge.host.DeleteSubagent(strings.TrimSpace(target))
		if err != nil {
			return nil, err
		}
		return marshalRlmResponse(result)
	})
}
func registerRlmCollect(handlers *HostRequestHandlers, bridge *RlmHostBridge) {
	handlers.Register("rlm.collect", func(payload HostRequestPayload) (json.RawMessage, error) {
		data, err := decodeRlmObject(payload.Data)
		if err != nil {
			return nil, err
		}
		targets := []string{}
		if raw, exists := data["targets"]; exists && !isRlmNull(raw) {
			var items []json.RawMessage
			if json.Unmarshal(raw, &items) != nil {
				return nil, errors.New("rlm.collect targets must be an array of child ids or names")
			}
			for _, item := range items {
				var target string
				if json.Unmarshal(item, &target) != nil || strings.TrimSpace(target) == "" {
					return nil, errors.New("rlm.collect targets must be non-empty strings")
				}
				targets = append(targets, strings.TrimSpace(target))
			}
		}
		timeout := uint64(0)
		if raw, exists := data["timeout_ms"]; exists && !isRlmNull(raw) {
			if json.Unmarshal(raw, &timeout) != nil || timeout > rlmCollectMaxTimeoutMS {
				return nil, fmt.Errorf("rlm.collect timeout_ms must be a non-negative integer up to %d", rlmCollectMaxTimeoutMS)
			}
		}
		results, err := bridge.host.Collect(targets, timeout)
		if err != nil {
			return nil, err
		}
		return marshalRlmResponse(map[string]any{"results": results})
	})
}
func registerRlmRename(handlers *HostRequestHandlers, bridge *RlmHostBridge) {
	handlers.Register("rlm.rename", func(payload HostRequestPayload) (json.RawMessage, error) {
		data, err := decodeRlmObject(payload.Data)
		if err != nil {
			return nil, err
		}
		name, present, err := optionalRawString(data["name"])
		if err != nil || !present {
			return nil, errors.New("rlm.rename name must be a string")
		}
		namePtr, err := NormalizeRequestedRlmSubagentSessionName(&name, "rlm.rename")
		if err != nil {
			return nil, err
		}
		if namePtr == nil {
			return nil, errors.New("rlm.rename name must be a string")
		}
		name, err = AssertDirectAgentMessageTarget(*namePtr)
		if err != nil {
			return nil, err
		}
		var sessionID *string
		if raw, exists := data["session_id"]; exists && !isRlmNull(raw) {
			var value string
			if json.Unmarshal(raw, &value) != nil || strings.TrimSpace(value) == "" {
				return nil, errors.New("rlm.rename session_id must be a non-empty string")
			}
			trimmed := strings.TrimSpace(value)
			sessionID = &trimmed
		}
		result, err := bridge.host.Rename(name, sessionID)
		if err != nil {
			return nil, err
		}
		return marshalRlmResponse(map[string]any{"name": result})
	})
}
func registerRlmSessionMessages(handlers *HostRequestHandlers, bridge *RlmHostBridge) {
	handlers.Register("rlm.session.messages", func(payload HostRequestPayload) (json.RawMessage, error) {
		data, err := decodeRlmObject(payload.Data)
		if err != nil {
			return nil, fmt.Errorf("rlm.session.messages is invalid: %w", err)
		}
		startRaw, startOK := data["start"]
		limitRaw, limitOK := data["limit"]
		rolesRaw, rolesOK := data["roles"]
		var start int64
		var limit uint64
		var roles []string
		if !startOK || json.Unmarshal(startRaw, &start) != nil || !limitOK || json.Unmarshal(limitRaw, &limit) != nil || !rolesOK || json.Unmarshal(rolesRaw, &roles) != nil {
			return nil, errors.New("rlm.session.messages is invalid: missing or invalid start, limit, or roles")
		}
		return bridge.host.SessionMessages(start, limit, roles)
	})
}

func optionalStringKwarg(kwargs map[string]json.RawMessage, key, operation string) (*string, error) {
	raw, exists := kwargs[key]
	if !exists || isRlmNull(raw) {
		return nil, nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return nil, fmt.Errorf("%s %s must be a string", operation, key)
	}
	return &value, nil
}
func cwdRlmKwarg(kwargs map[string]json.RawMessage, operation string) (*string, error) {
	raw, exists := kwargs["cwd"]
	if !exists {
		return nil, nil
	}
	var cwd string
	if json.Unmarshal(raw, &cwd) != nil || strings.TrimSpace(cwd) == "" {
		return nil, fmt.Errorf("%s cwd must be a non-empty string", operation)
	}
	cwd = strings.TrimSpace(cwd)
	return &cwd, nil
}
func rejectUnsupportedRlmKwargs(kwargs map[string]json.RawMessage, operation string, supported ...string) error {
	allowed := make(map[string]bool, len(supported))
	for _, key := range supported {
		allowed[key] = true
	}
	unsupported := make([]string, 0)
	for key := range kwargs {
		if !allowed[key] {
			unsupported = append(unsupported, key)
		}
	}
	if len(unsupported) == 0 {
		return nil
	}
	sort.Strings(unsupported)
	return fmt.Errorf("Unsupported %s kwargs: %s", operation, strings.Join(unsupported, ", "))
}
func decodeRlmObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var data map[string]json.RawMessage
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		if err == nil {
			err = errors.New("expected object")
		}
		return nil, err
	}
	return data, nil
}
func optionalRawString(raw json.RawMessage) (string, bool, error) {
	if raw == nil || isRlmNull(raw) {
		return "", false, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false, err
	}
	return value, true, nil
}
func isRlmNull(raw json.RawMessage) bool { return strings.TrimSpace(string(raw)) == "null" }
func marshalRlmResponse(value any) (json.RawMessage, error) {
	data, err := json.Marshal(value)
	return json.RawMessage(data), err
}

// parentSessionPath reads the parentSession recorded in a session file's header.
func parentSessionPath(path *string) *string {
	if path == nil {
		return nil
	}
	file, err := os.Open(*path)
	if err != nil {
		return nil
	}
	defer file.Close()
	line, err := bufio.NewReader(file).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil
	}
	var header struct {
		ParentSession string `json:"parentSession"`
	}
	if json.Unmarshal(line, &header) != nil || header.ParentSession == "" {
		return nil
	}
	return &header.ParentSession
}
