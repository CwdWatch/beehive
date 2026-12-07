package core

import (
	"encoding/json"
	"fmt"
	"log"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// NewAgentSession binds a running agent loop to its persisted session.
func NewAgentSession(loop *agent.Agent, session *SessionManager, promptTemplates []PromptTemplate) *AgentSession {
	return NewAgentSessionWithHarnessDigest(loop, session, promptTemplates, nil)
}

// NewAgentSessionWithHarnessDigest builds the session with its initial digest inputs.
func NewAgentSessionWithHarnessDigest(loop *agent.Agent, session *SessionManager, promptTemplates []PromptTemplate, digest *HarnessDigestContext) *AgentSession {
	engine := &AgentSession{
		Agent: loop, Session: session, PromptTemplates: promptTemplates,
		SlashCommands: BuiltinSlashCommandRegistry(), HarnessDigest: digest,
		Compaction: DefaultCompactionSettings(), AutoRefine: DefaultAutoRefineGates(),
		CompactAutoRefine: &CompactAutoRefineState{}, PendingNextTurnRows: &CustomMessageMailbox{},
		CompactionFlight: &sync.Mutex{}, RefinementsInFlight: &atomic.Uint64{},
		RefinementCancel: agent.NewAbortController(),
	}
	if loop != nil {
		loop.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error { persistEvent(engine, event); return nil })
	}
	runtime.SetFinalizer(engine, func(session *AgentSession) { session.Close() })
	return engine
}

// PromptSegments lists prompt segments or persists and applies one edit.
func (session *AgentSession) EditPromptSegments(edit *PromptSegmentEdit) ([]SessionPromptSegment, error) {
	session.promptMu.Lock()
	defer session.promptMu.Unlock()
	if session.PromptSegments == nil {
		return nil, fmt.Errorf("this session has no editable system prompt")
	}
	if edit != nil {
		if err := session.PromptSegments.Edit(*edit); err != nil {
			return nil, err
		}
		if session.Agent != nil {
			session.Agent.SetSystemPrompt(session.PromptSegments.Effective())
		}
		if session.SkillTelemetry != nil {
			session.SkillTelemetry.NotePromptSegmentEdit()
		}
	}
	return session.PromptSegments.List(), nil
}

// TryEditedSystemPrompt reads the effective prompt without waiting on an edit.
func (session *AgentSession) TryEditedSystemPrompt() *string {
	if !session.promptMu.TryLock() {
		return nil
	}
	defer session.promptMu.Unlock()
	if session.PromptSegments == nil {
		return nil
	}
	prompt := session.PromptSegments.Effective()
	return &prompt
}

// AgentLoop returns the underlying agent loop.
func (session *AgentSession) AgentLoop() *agent.Agent { return session.Agent }

// SharedPersistence returns the session persistence shared with host handlers.
func (session *AgentSession) SharedPersistence() *SessionManager { return session.Session }

// SessionID returns the persistence identity.
func (session *AgentSession) SessionID() string {
	session.sessionMu.Lock()
	defer session.sessionMu.Unlock()
	if session.Session == nil {
		return ""
	}
	return session.Session.GetSessionID()
}

// RestoreWindowedContext adopts a retained window and restores its loop messages.
func (session *AgentSession) RestoreWindowedContext(window *WindowedSessionStore) {
	if session.Session == nil {
		return
	}
	session.sessionMu.Lock()
	session.Session.AdoptWindow(window)
	messages := session.Session.ActiveContext().Messages
	session.sessionMu.Unlock()
	if session.Agent != nil {
		session.Agent.SetMessages(sessionContextMessagesToLoop(messages))
	}
}

// RestoreAdmittedPrompt restores model context before admission while keeping the durable rows.
func (session *AgentSession) RestoreAdmittedPrompt(leaf *string) error {
	session.sessionMu.Lock()
	defer session.sessionMu.Unlock()
	entries := copyEntries(session.Session.activeBranchEntries())
	var messages []types.AgentMessage
	var admitted []string
	keepingAdmitted := leaf == nil
	for _, entry := range entries {
		if keepingAdmitted && entry.Type == "message" && entryRole(entry) == "user" {
			admitted = append(admitted, entry.ID)
		}
		if !keepingAdmitted && entry.ID == *leaf {
			keepingAdmitted = true
		}
	}
	if !keepingAdmitted {
		return fmt.Errorf("prompt context boundary %s is absent from the retained transcript", *leaf)
	}
	if leaf != nil {
		messages = buildSessionContext(entries, leaf).Messages
	}
	if err := session.Session.ReplayAdmittedUserRows(admitted); err != nil {
		return err
	}
	if session.Agent != nil {
		session.Agent.SetMessages(sessionContextMessagesToLoop(messages))
	}
	return nil
}

// SessionName returns the optional display name.
func (session *AgentSession) SessionName() *string {
	session.sessionMu.Lock()
	defer session.sessionMu.Unlock()
	if session.Session == nil {
		return nil
	}
	name := session.Session.GetSessionName()
	if name == nil {
		return nil
	}
	value := *name
	return &value
}

// Entries returns retained entries excluding the file header.
func (session *AgentSession) Entries() []FileEntry {
	session.sessionMu.Lock()
	defer session.sessionMu.Unlock()
	if session.Session == nil {
		return nil
	}
	entries := session.Session.RetainedEntries()
	result := make([]FileEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Type != "header" {
			result = append(result, entry)
		}
	}
	return result
}

// SetModel switches the loop model and persists the model-change row.
func (session *AgentSession) SetModel(model *types.Model, provider, modelID string) error {
	wire, err := modelForAgent(model)
	if err != nil {
		return err
	}
	if session.Agent != nil {
		session.Agent.SetModel(wire)
	}
	session.sessionMu.Lock()
	defer session.sessionMu.Unlock()
	if session.Session == nil {
		return fmt.Errorf("session persistence is unavailable")
	}
	_, err = session.Session.AppendModelChange(provider, modelID)
	return err
}

// SetModelAndThinkingLevel atomically updates both loop settings before persisting the model row.
func (session *AgentSession) SetModelAndThinkingLevel(model *types.Model, provider, modelID string, level agent.ThinkingLevel) error {
	wire, err := modelForAgent(model)
	if err != nil {
		return err
	}
	if session.Agent != nil {
		session.Agent.SetModelAndThinkingLevel(wire, level)
	}
	session.sessionMu.Lock()
	defer session.sessionMu.Unlock()
	if session.Session == nil {
		return fmt.Errorf("session persistence is unavailable")
	}
	_, err = session.Session.AppendModelChange(provider, modelID)
	return err
}

// SetThinkingLevel updates the loop and persists the explicit level change.
func (session *AgentSession) SetThinkingLevel(level agent.ThinkingLevel) error {
	if session.Agent != nil {
		session.Agent.SetThinkingLevel(level)
	}
	session.sessionMu.Lock()
	defer session.sessionMu.Unlock()
	if session.Session == nil {
		return fmt.Errorf("session persistence is unavailable")
	}
	_, err := session.Session.AppendThinkingLevelChange(fmt.Sprintf("%v", level))
	return err
}

func modelForAgent(model *types.Model) (agent.Model, error) {
	if model == nil {
		return agent.Model{}, fmt.Errorf("model is required")
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return agent.Model{}, err
	}
	var wire agent.Model
	if err := json.Unmarshal(encoded, &wire); err != nil {
		return agent.Model{}, err
	}
	return wire, nil
}

func persistEvent(session *AgentSession, event agent.AgentEvent) {
	if session.Session == nil {
		return
	}
	session.sessionMu.Lock()
	defer session.sessionMu.Unlock()
	switch event.Kind {
	case "messageEnd":
		if event.Message == nil {
			return
		}
		converted, ok := LoopMessageToSession(*event.Message)
		if !ok {
			return
		}
		if converted.Standard == nil {
			custom := converted.Custom
			if _, err := session.Session.AppendCustomMessageRetained(custom.CustomType, custom.Content, custom.Display, custom.Details); err != nil {
				log.Printf("beehive: message row not persisted: %v", err)
			}
			return
		}
		raw, err := json.Marshal(*event.Message)
		if err != nil {
			log.Printf("beehive: message row not persisted: %v", err)
			return
		}
		message := types.AgentMessage{Role: event.Message.RoleName(), Raw: raw}
		if _, err := session.Session.AppendMessageRetained(message); err != nil {
			log.Printf("beehive: message row not persisted: %v", err)
		}
	case "toolExecutionStart":
		args, err := json.Marshal(event.Args)
		if err != nil {
			log.Printf("beehive: tool_started arguments not persisted: %v", err)
			return
		}
		if _, err := session.Session.AppendToolStarted(event.ToolCallID, event.ToolName, args); err != nil {
			log.Printf("beehive: tool_started row not persisted: %v", err)
		}
	case "toolExecutionProgress":
		if _, err := session.Session.AppendToolProgress(event.ToolCallID, event.ToolName, event.ElapsedMS); err != nil {
			log.Printf("beehive: tool_progress row not persisted: %v", err)
		}
	case "agentStart", "agentEnd":
		if !session.Session.persist {
			return
		}
		cwd := session.Session.cwd
		git := CaptureGitContext(cwd)
		if git != nil {
			if converted := toTypesGit(git); converted != nil {
				session.Session.RecordGitStateIfChanged(*converted)
			}
		}
	}
}

// Close cancels any auto-refinement run owned by the session.
func (session *AgentSession) Close() {
	runtime.SetFinalizer(session, nil)
	if session.RefinementCancel != nil {
		session.RefinementCancel.Abort()
	}
	if session.Plugins != nil && session.Plugins.Host != nil {
		session.Plugins.Host.Close()
	}
}
