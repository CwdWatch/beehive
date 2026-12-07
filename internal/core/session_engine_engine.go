package core

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"weak"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

type Model = agent.Model
type AgentInitialState = agent.AgentInitialState
type ThinkingLevel = agent.ThinkingLevel
type StreamFn = agent.StreamFn
type AgentTool = agent.AgentTool
type QueueMode = agent.QueueMode
type Agent = agent.Agent

type SessionEngineConfig struct {
	CWD, AgentDir                                                           string
	Model                                                                   *Model
	ThinkingLevel                                                           *ThinkingLevel
	StreamFn                                                                StreamFn
	Tools                                                                   []AgentTool
	CustomSystemPrompt                                                      *string
	PromptGuidelines, GenericMCPServers                                     []string
	AllowRecursion                                                          *bool
	SessionManager                                                          *SessionManager
	ExtraHostHandlers                                                       *HostRequestHandlers
	ConversationLogPath                                                     *string
	AdditionalSkillPaths, AdditionalPromptPaths, ExtraBuiltinSkillOverrides []string
	RlmSubagentHost                                                         RlmSubagentHost
	RlmUsageStore                                                           RlmChildUsageStore
	Inbox                                                                   *SessionInbox
	ProgressNoteEmit                                                        RlmProgressNoteEmit
	RlmDepth                                                                *uint32
	FactoryChild, Daemonless                                                bool
	DeferInitialHarnessDigest                                               bool
	ModelInfo                                                               *types.Model
	Telemetry                                                               *TelemetryWiring
	QueuedGoalContextPurge                                                  func()
	QueuedSteeringProbe                                                     func() bool
	ShouldStopAfterTurn                                                     ShouldStopAfterTurnFunc
	SteeringMode, FollowUpMode                                              *QueueMode
	PrewarmIpythonKernel                                                    *bool
	KernelReadyGate                                                         *KernelReadyGate
	OnBackgroundWorkSettled                                                 func()
	BashNoticeWake                                                          *BashNoticeWake
	MCPManager                                                              *MCPManager
	CronStore                                                               *KernelCronWiring
	ImageModelRouter                                                        *ImageModelRouter
	SemanticEdges                                                           *SemanticEdgeIdentity
	OnLateSentAgentMessage                                                  LateSentAgentMessageHandler
}
type SessionEngine struct {
	Session                *AgentSession
	Skills                 []Skill
	SkillDiagnostics       []ResourceDiagnostic
	PromptTemplates        []PromptTemplate
	AgentsFiles            []ContextFile
	SystemPrompt           string
	GoalDriver             *GoalDriver
	goalMu                 sync.Mutex
	QueuedGoalContextPurge func()
	MCPManager             *MCPManager
	TurnBoundary           *TurnBoundaryRequests
	Telemetry              *SessionTelemetry
	RlmUsage               *RlmChildUsageAttributions
	FactoryHost            *FactoryHost
	RlmProgressNotes       *RlmProgressNotes
	Provisioner            *IpythonKernelProvisioner
	ToolOutputStats        *ToolOutputStats
}

func CreateSession(ctx context.Context, config *SessionEngineConfig) (*SessionEngine, error) {
	if config == nil {
		return nil, fmt.Errorf("session engine config is required")
	}
	cwd := config.CWD
	manager := config.SessionManager
	if manager == nil {
		manager = NewSessionManager(cwd)
	}
	conversationLog := manager.SessionFile()
	if conversationLog == "" && config.ConversationLogPath != nil {
		conversationLog = *config.ConversationLogPath
	}
	var conversationLogPath *string
	if conversationLog != "" {
		conversationLogPath = &conversationLog
	}
	settings := CreateSettingsManager(cwd, config.AgentDir)
	snap, err := snapshotSettings(settings)
	if err != nil {
		return nil, err
	}
	wiring, err := wireSessionRuntime(ctx, manager, config.AgentDir, RlmWiring{SubagentHost: config.RlmSubagentHost, UsageStore: config.RlmUsageStore, ProgressNoteEmit: config.ProgressNoteEmit, Inbox: config.Inbox}, config.QueuedGoalContextPurge, config.CronStore)
	if err != nil {
		return nil, err
	}
	mcp, err := prepareMCP(ctx, config, settings)
	if err != nil {
		return nil, err
	}
	resources, err := LoadResources(ResourceLoaderOptions{CWD: cwd, AgentDir: config.AgentDir, Settings: settings, ExtraBuiltinSkillOverrides: mcp.SkillOverrides, AdditionalSkillPaths: config.AdditionalSkillPaths, AdditionalPromptPaths: config.AdditionalPromptPaths, SystemPrompt: config.CustomSystemPrompt, AppendSystemPrompt: config.PromptGuidelines})
	if err != nil {
		return nil, err
	}
	skillProblems := make([]SkillStatus, 0)
	for _, status := range resources.SkillStatuses {
		if status.IsProblem() {
			skillProblems = append(skillProblems, status)
		}
	}
	if config.Model == nil {
		return nil, fmt.Errorf("a resolved model is required")
	}
	model := *config.Model
	if config.StreamFn == nil {
		return nil, fmt.Errorf("a provider stream_fn is required")
	}
	stream := config.StreamFn
	modelInfo := ResolveModelInfo(config.ModelInfo, &model)
	sessionID := wiring.Session.SessionID()
	host, err := registerHostHandlers(ctx, config, wiring, mcp.Manager, snap, modelInfo, sessionID)
	if err != nil {
		return nil, err
	}
	kernel, err := startKernel(ctx, config, &host, snap, resources, mcp, sessionID)
	if err != nil {
		return nil, err
	}
	published := false
	defer func() {
		if !published {
			kernel.Provisioner.Dispose(&KernelShutdownOptions{Snapshot: false})
		}
	}()
	sessionPrompt, err := buildSessionPrompt(ctx, config, resources, kernel, mcp, modelInfo, conversationLogPath, host.SessionArtifactDir)
	if err != nil {
		return nil, err
	}
	systemPrompt := sessionPrompt.Effective()
	var group *GroupLookup
	if host.SessionArtifactDir != nil {
		if lookup, ok := GroupLookupForArtifactDir(config.AgentDir, *host.SessionArtifactDir); ok {
			group = &lookup
		}
	}
	digest := HarnessDigestContext{GlobalDir: GetGlobalHarnessStateDir(config.AgentDir), LocalDir: host.LocalHarnessDir, Group: group, IncludeIPython: activeToolNamesContain(kernel.ActiveToolNames, "python_repl"), IncludeShellExamples: activeToolNamesContain(kernel.ActiveToolNames, "bash"), IncludeRefine: kernel.HasRefineSkill}
	thinking := agent.ThinkingOff
	if config.ThinkingLevel != nil {
		thinking = *config.ThinkingLevel
	}
	history, err := restoreHistory(ctx, config, wiring, snap, &model, thinking, skillProblems, kernel.BootNoticeRows)
	if err != nil {
		return nil, err
	}
	factoryModel := model
	agentStreams, sessionStreams := buildStreamChain(config, snap, stream, host.Plugins)
	toolStats := sessionStreams.ToolOutputStats
	agent, err := buildAgent(config, snap, sessionID, AgentInitialState{SystemPrompt: &systemPrompt, Model: &model, ThinkingLevel: &thinking, Tools: kernel.Tools, Messages: history}, agentStreams)
	if err != nil {
		return nil, err
	}
	session, telemetryAgent, err := wireSession(ctx, WireInputs{Config: config, Wiring: wiring, Resources: resources, Snap: snap, Host: host, Kernel: kernel, Agent: agent, Streams: sessionStreams, SessionPrompt: sessionPrompt, DigestContext: digest, ModelInfo: modelInfo, ModelContextWindow: model.ContextWindow})
	if err != nil {
		return nil, err
	}
	telemetry := installTelemetry(config, wiring, host, kernel, session, telemetryAgent)
	goal := wiring.Runtime.GoalDriver()
	if err := ChargeBilledRowsTo(ctx, wiring.RlmUsage.Store(), goal, telemetry); err != nil {
		return nil, err
	}
	factory := NewFactoryHost(FactoryHostConfig{AgentDir: config.AgentDir, GlobalHarnessDir: GetGlobalHarnessStateDir(config.AgentDir), LocalHarnessDir: host.LocalHarnessDir, Group: group, SessionModel: &factoryModel, AllowedModels: snap.FactoryAllowedModels})
	published = true
	return &SessionEngine{Session: session, Skills: resources.Skills, SkillDiagnostics: resources.SkillDiagnostics, PromptTemplates: resources.Prompts, AgentsFiles: resources.AgentsFiles, SystemPrompt: systemPrompt, GoalDriver: goal, QueuedGoalContextPurge: config.QueuedGoalContextPurge, MCPManager: mcp.Manager, TurnBoundary: host.TurnBoundary, Telemetry: telemetry, RlmUsage: wiring.RlmUsage, FactoryHost: factory, RlmProgressNotes: wiring.Rlm.Notes, Provisioner: kernel.Provisioner, ToolOutputStats: toolStats}, nil
}
func activeToolNamesContain(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
func (e *SessionEngine) RetainedToolOutput() ToolOutputStats {
	e.ToolOutputStats.mu.RLock()
	defer e.ToolOutputStats.mu.RUnlock()
	return *e.ToolOutputStats
}
func (e *SessionEngine) UpdateModelFacts(model *types.Model) {
	e.TurnBoundary.RebindModelFacts(ModelInfo{ID: model.ID, Provider: model.Provider, Input: model.Input}, positiveWindow(model.ContextWindow))
}
func (e *SessionEngine) KernelProvisionerWeak() weak.Pointer[IpythonKernelProvisioner] {
	return weak.Make(e.Provisioner)
}
func (e *SessionEngine) HasBackgroundBash() bool {
	provisioner := e.KernelProvisionerWeak().Value()
	if provisioner == nil {
		return false
	}
	manager := provisioner.Manager()
	return manager != nil && manager.hasBackgroundWork()
}
func (e *SessionEngine) ExpandSkillSubmission(text string) string {
	expanded, _ := ExpandSkillCommand(text, e.Skills)
	return expanded
}
func (e *SessionEngine) RecordLateSentAgentMessage(ctx context.Context, toolCallID string, message KernelSentAgentMessage) error {
	return RecordLateSentAgentMessage(ctx, e.Session.Session, e.Session.Agent, toolCallID, message)
}
func (e *SessionEngine) PurgeQueuedGoalContexts() {
	if e.QueuedGoalContextPurge != nil {
		e.QueuedGoalContextPurge()
	}
}
func (e *SessionEngine) Prompt(ctx context.Context, text string, options PromptOptions) (PromptOutcome, error) {
	return e.Session.Prompt(ctx, text, options)
}
func (e *SessionEngine) DisposeKernel(ctx context.Context) error {
	e.Session.CancelRefinement()
	ai.CloseWebSocketSessions(e.Session.Agent.SessionID())
	e.Provisioner.Dispose(nil)
	return nil
}
func (e *SessionEngine) FactoryActivity(ctx context.Context, action string, runID, specID *string, timeoutMS *uint64) (json.RawMessage, error) {
	request, err := ParseFactoryActivityRequest(action, runID, specID, timeoutMS)
	if err != nil {
		return nil, err
	}
	if request.Action == "run" {
		if request.SpecID == nil {
			return nil, fmt.Errorf("factory activity run requires specId")
		}
		if err := e.FactoryHost.PreflightRun(ctx, *request.SpecID); err != nil {
			return nil, err
		}
	}
	manager := e.Provisioner.Manager()
	if manager == nil {
		return nil, fmt.Errorf("Kernel is not running")
	}
	return manager.factoryActivity(action, runID, specID, timeoutMS)
}
func (e *SessionEngine) BashActivity(ctx context.Context, action string, activityID *string, lines int) (json.RawMessage, error) {
	manager := e.Provisioner.Manager()
	if manager == nil {
		return nil, fmt.Errorf("Kernel is not running")
	}
	return manager.bashActivity(action, activityID, lines)
}

// MCPResourceGating resolves prompt resources from global MCP settings.
func MCPResourceGating(settings *SettingsManager, agentDir string) ([]string, []string, *MCPManager, error) {
	readGlobal := func() Settings {
		raw, err := settings.storage.Read(SettingsScopeGlobal)
		if err != nil || raw == nil {
			return Settings{}
		}
		fresh, _, err := migrateAndLoadSettings(*raw)
		if err != nil {
			return Settings{}
		}
		return fresh
	}
	getServers := func() map[string]McpServerConfig {
		global := readGlobal()
		servers, _ := decodeMCPServers(global.mcpServers)
		return servers
	}
	if _, err := decodeMCPServers(settings.GlobalSettings().mcpServers); err != nil {
		return nil, nil, nil, err
	}
	manager := NewMCPManager(MCPManagerOptions{
		AuthStorage:       NewFileAuthStorage(agentDir, NewMcpOAuth(getServers)),
		GetUserServers:    getServers,
		GetCatalogSources: func() []string { return readGlobal().mcpCatalogSources },
		AgentDir:          agentDir,
	})
	return manager.disabledBuiltinSkillOverrides(), manager.enabledPersistentGenericServers(), manager, nil
}

func decodeMCPServers(raw *json.RawMessage) (map[string]McpServerConfig, error) {
	if raw == nil {
		return nil, nil
	}
	var rows map[string]json.RawMessage
	if err := json.Unmarshal(*raw, &rows); err != nil {
		return nil, fmt.Errorf("decode MCP servers: %w", err)
	}
	servers := make(map[string]McpServerConfig, len(rows))
	for name, row := range rows {
		var server McpServerConfig
		if err := json.Unmarshal(row, &server); err == nil {
			servers[name] = server
		}
	}
	return servers, nil
}
