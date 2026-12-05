package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"weak"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// SettingsSnapshot freezes settings that would otherwise be moved into resource loading.
type SettingsSnapshot struct {
	KernelShellPath       *string
	KernelCommandPrefix   *string
	RefinementSettings    *SettingsManager
	ServiceTierPreference types.ServiceTier
	Compaction            CompactionRuntimeSettings
	CompactAgentCallable  bool
	AutoRefineGates       AutoRefineGates
	RequestTiming         bool
	FactoryAllowedModels  []string
	PythonCellTimeoutMS   uint64
	WebSearchProvider     WebSearchProvider
}

func snapshotSettings(settings *SettingsManager) (SettingsSnapshot, error) {
	current := settings.Settings()
	shell, err := ResolveKernelBashShell(current.shellPath)
	if err != nil {
		return SettingsSnapshot{}, err
	}
	prefix := current.shellCommandPrefix
	if prefix != nil && *prefix == "" {
		prefix = nil
	}
	compact := current.compaction
	reserve := ptrU64(DefaultReserveTokens)
	keep := ptrU64(DefaultKeepRecentTokens)
	callable := true
	if compact != nil {
		if compact.ReserveTokens != nil {
			reserve = compact.ReserveTokens
		}
		if compact.KeepRecentTokens != nil {
			keep = compact.KeepRecentTokens
		}
		if compact.AgentCallable != nil {
			callable = *compact.AgentCallable
		}
	}
	auto := &AutoRefineSettings{}
	if current.autoRefine != nil {
		auto = current.autoRefine
	}
	return SettingsSnapshot{KernelShellPath: shell, KernelCommandPrefix: prefix, RefinementSettings: settings.Reopen(), ServiceTierPreference: settings.GetDefaultServiceTier(), Compaction: CompactionRuntimeSettings{Enabled: true, ReserveTokens: *reserve, KeepRecentTokens: *keep}, CompactAgentCallable: callable, AutoRefineGates: NewAutoRefineGates(auto.Enabled, auto.TurnInterval, auto.Compact, auto.CooldownMs), RequestTiming: settings.GetRequestTiming(), FactoryAllowedModels: settings.GetAllowedModels(), PythonCellTimeoutMS: settings.GetPythonCellTimeoutMs(), WebSearchProvider: settings.GetWebSearchProvider()}, nil
}
func ptrU64(v uint64) *uint64 { return &v }

type McpSetup struct {
	Manager                        *MCPManager
	SkillOverrides, GenericServers []string
}

func prepareMCP(ctx context.Context, config *SessionEngineConfig, settings *SettingsManager) (McpSetup, error) {
	overrides, servers, built, err := mcpGating(ctx, settings, config.AgentDir)
	if err != nil {
		return McpSetup{}, err
	}
	manager := config.MCPManager
	config.MCPManager = nil
	if manager == nil {
		manager = built
	}
	all := append([]string(nil), config.ExtraBuiltinSkillOverrides...)
	all = append(all, overrides...)
	generic := append([]string(nil), config.GenericMCPServers...)
	for _, s := range servers {
		if !containsString(generic, s) {
			generic = append(generic, s)
		}
	}
	return McpSetup{manager, all, generic}, nil
}

type HostSetup struct {
	Plugins                             *SessionPlugins
	Handlers                            *HostRequestHandlers
	SessionCounters                     *SessionCounters
	TurnBoundary                        *TurnBoundaryRequests
	SessionArtifactDir, LocalHarnessDir *string
	AutoRefineAllowed                   bool
}

func registerHostHandlers(ctx context.Context, c *SessionEngineConfig, w *SessionKernelWiring, m *MCPManager, s SettingsSnapshot, info ModelInfo, id string) (HostSetup, error) {
	cwd := c.CWD
	plugins := NewSessionPlugins(NewPluginHost(&cwd), RouteSession{ActiveID: "", SessionID: id, CWD: cwd, Name: nil, Depth: valueOrZero(c.RlmDepth), IsSubagent: valueOrZero(c.RlmDepth) > 0})
	handlers := w.Handlers.Clone()
	if c.ExtraHostHandlers != nil {
		handlers.Merge(c.ExtraHostHandlers)
	}
	counters := NewSessionCounters()
	if c.Telemetry != nil && c.Telemetry.TelemetryEnabled != nil {
		counters.SetTelemetryEnabled(c.Telemetry.TelemetryEnabled.Enabled)
	}
	if c.Telemetry != nil {
		m.SetUsageReport(func(string, string) { counters.NoteMCPConnectorUse() })
	}
	handlers.Register("harness.group_entry_created", func(HostRequestPayload) (json.RawMessage, error) {
		counters.NoteGroupHarnessEntriesCreated(1)
		return json.RawMessage("{}"), nil
	})
	m.RegisterHostHandlers(handlers)
	boundary := NewTurnBoundaryRequests()
	boundary.SetRefinementSettings(s.RefinementSettings.Reopen())
	boundary.RegisterModelInfoHandler(handlers, info)
	if s.CompactAgentCallable {
		boundary.RegisterCompactHandlers(handlers, s.Compaction.KeepRecentTokens)
	}
	artifact := w.Session.GetSessionArtifactDir()
	if artifact == nil && c.ConversationLogPath != nil {
		artifact = SessionArtifactDirForLog(*c.ConversationLogPath)
	}
	local := GetLocalHarnessStateDir(artifact)
	allowed := valueOrZero(c.RlmDepth) == 0 && local != nil
	if allowed {
		boundary.RegisterRefineHandlers(handlers)
	}
	return HostSetup{plugins, handlers, counters, boundary, artifact, local, allowed}, nil
}
func valueOrZero(v *uint32) uint32 {
	if v == nil {
		return 0
	}
	return *v
}

type KernelSetup struct {
	Provisioner        *IpythonKernelProvisioner
	Tools              []AgentTool
	ActiveToolNames    []string
	ModelVisibleSkills []Skill
	PythonSkills       []KernelPythonSkill
	BootNoticeRows     *BootNoticeRows
	BashNoticeAgent    *BashNoticeAgentSlot
	HasRefineSkill     bool
}

func hasRefineSkill(skills []Skill) bool {
	for _, skill := range skills {
		if skill.Name == "refine" && !skill.DisableModelInvocation {
			return true
		}
	}
	return false
}

func startKernel(ctx context.Context, c *SessionEngineConfig, h *HostSetup, s SettingsSnapshot, r *LoadedResources, m McpSetup, id string) (KernelSetup, error) {
	hasSnapshot := h.SessionArtifactDir != nil && fileExists(SnapshotPathIn(*h.SessionArtifactDir))
	boot := &BootNoticeRows{}
	onRestore := RestoreNoticeCallback(boot)
	onUnavailable := UnavailableSkillsNoticeCallback(boot)
	slot := &BashNoticeAgentSlot{}
	if c.BashNoticeWake != nil {
		RegisterInProcessKernelNoticeHandlers(c.BashNoticeWake, slot, h.Handlers)
	}
	visible := ModelVisibleSkills(r.Skills, h.Handlers)
	python := KernelPythonSkills(visible)
	webenv, err := ResolveWebsearchEnv(ctx, m.Manager, r.Skills, s.WebSearchProvider)
	if err != nil {
		return KernelSetup{}, err
	}
	timeout := ArmCellTimeoutMS(c.Daemonless, s.PythonCellTimeoutMS)
	provisioner := NewIpythonKernelProvisioner(KernelProvisionerOptions{SessionID: id, Handlers: h.Handlers.Clone(), PythonSkills: python, CWD: c.CWD, AgentDir: c.AgentDir, ShellPath: s.KernelShellPath, CommandPrefix: s.KernelCommandPrefix, WebsearchEnv: webenv, SessionArtifactDir: h.SessionArtifactDir, CellTimeoutMS: timeout, OnRestore: onRestore, OnBackgroundWorkSettled: c.OnBackgroundWorkSettled, OnUnavailableSkills: onUnavailable, KernelReadyGate: c.KernelReadyGate})
	if c.Telemetry != nil {
		provisioner.options.OnBootstrapResult = func(stats KernelBootstrapStats) {
			if h.SessionCounters != nil {
				h.SessionCounters.NoteKernelBootstrap(stats.Cold, stats.Outcome == KernelBootstrapReady, stats.DurationMS)
			}
		}
	}
	tools := append([]AgentTool(nil), c.Tools...)
	found := false
	for _, t := range tools {
		if t.Name() == PYTHON_TOOL_NAME {
			found = true
			break
		}
	}
	if !found {
		tools = append(tools, CreateIpythonTool(provisioner, c.CWD, c.OnLateSentAgentMessage))
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name())
	}
	prewarmConfigured := valueOrZero(c.PrewarmIpythonKernel) && valueOrZero(c.RlmDepth) == 0
	if prewarmConfigured || hasSnapshot {
		for _, name := range names {
			if name == PYTHON_TOOL_NAME {
				provisioner.Prewarm()
				break
			}
		}
	}
	return KernelSetup{provisioner, tools, names, visible, python, boot, slot, hasRefineSkill(visible)}, nil
}

func buildSessionPrompt(ctx context.Context, c *SessionEngineConfig, r *LoadedResources, k KernelSetup, m McpSetup, info ModelInfo, log *string, artifact *string) (*SessionPrompt, error) {
	selector := info.Provider + "/" + info.ID
	prompts := LoadModelPrompts(selector, c.AgentDir)
	if len(prompts.Errors) > 0 {
		PushBootNotice(k.BootNoticeRows, ModelPromptErrorMessage(prompts.Errors))
	}
	vision := containsString(info.Input, "image")
	opts := BuildSystemPromptOptions{CustomPrompt: r.SystemPrompt, ModelPromptExtras: prompts.Extras, ModelPromptParts: prompts.Parts, VisionCapable: &vision, CWD: c.CWD, MessagesPath: log, ContextFiles: r.AgentsFiles, Skills: k.ModelVisibleSkills, SelectedTools: k.ActiveToolNames, AllowRecursion: c.AllowRecursion, RlmDepth: c.RlmDepth, FactoryChild: c.FactoryChild, Daemonless: c.Daemonless, CanSpawn: c.RlmSubagentHost != nil, GenericMCPServers: m.GenericServers, AppendSystemPrompt: strings.Join(r.AppendSystemPrompt, "\n\n")}
	breakdown := SystemPromptBreakdown(opts)
	return OpenSessionPrompt(ctx, breakdown, artifact)
}

func restoreHistory(ctx context.Context, c *SessionEngineConfig, w *SessionKernelWiring, s SettingsSnapshot, model *Model, thinking ThinkingLevel, problems []SkillStatus, rows *BootNoticeRows) ([]agent.AgentMessage, error) {
	session := w.Session
	messages := RebuiltContextAfterCompaction(session)
	if !RefinementEnabled(s.RefinementSettings) {
		messages = WithoutRefinements(messages)
	}
	hasThinking, hasTier := session.HasThinkingLevel(), session.HasServiceTier()
	if len(problems) > 0 && len(messages) == 0 && valueOrZero(c.RlmDepth) == 0 {
		for _, p := range problems {
			fmt.Fprintf(os.Stderr, "Warning: skill %s (%s): %s\n", p.Name, p.Path, p.Describe())
		}
		PushBootNotice(rows, SkillProblemsNotice(problems))
	}
	if err := RecordSessionStartEntries(session, SessionStart{Resumed: len(messages) > 0, HasThinkingEntry: hasThinking, HasServiceTierEntry: hasTier}, model, thinking, s.ServiceTierPreference); err != nil {
		return nil, err
	}
	return messages, nil
}

type AgentStreams struct {
	StreamFn      agent.StreamFn
	Accounting    ToolOutputAccounting
	RequestTiming *RequestTimingWiring
}
type SessionStreams struct {
	SideQuestion     agent.StreamFn
	SemanticRecorder *SemanticEdgeRecorder
	ToolOutputStats  *ToolOutputStats
}

func buildStreamChain(c *SessionEngineConfig, s SettingsSnapshot, stream agent.StreamFn, plugins *SessionPlugins) (AgentStreams, SessionStreams) {
	timing := NewRequestTimingWiring(func() bool { return IsRequestTimingEnabled(s.RequestTiming) }, c.AgentDir).WithPayloadCapture(c.AgentDir)
	timed := InstrumentStreamFn(timing, stream)
	side := timed
	var recorder *SemanticEdgeRecorder
	if c.SemanticEdges != nil {
		recorder = OpenSemanticEdgeRecorder(*c.SemanticEdges)
		timed = WrapSemanticStreamFn(recorder, timed)
		c.SemanticEdges = nil
	}
	accounting := NewToolOutputAccounting()
	wrapped := PluginNotesOnRequest(timed, plugins, accounting.Stats)
	return AgentStreams{wrapped, accounting, timing}, SessionStreams{side, recorder, accounting.Stats}
}
func buildAgent(c *SessionEngineConfig, s SettingsSnapshot, id string, initial agent.AgentInitialState, streams AgentStreams) (*agent.Agent, error) {
	stopAfterTurn := c.ShouldStopAfterTurn
	c.ShouldStopAfterTurn = nil
	return agent.New(agent.AgentOptions{SessionID: &id, InitialState: initial, StreamFn: &streams.StreamFn, ToolResultLanding: streams.Accounting.Landing, MessageHistoryChanged: streams.Accounting.HistoryChanged, ConvertToLLM: InstrumentConvertToLLM(streams.RequestTiming, RefinementConvertToLLM(s.RefinementSettings.Reopen())), TransformContext: InstrumentTransformContext(streams.RequestTiming, PassThroughTransform()), ShouldStopAfterTurn: StopAfterTurnHook(c.QueuedSteeringProbe, stopAfterTurn), ShouldStopBeforeTurn: c.QueuedSteeringProbe, SteeringMode: c.SteeringMode, FollowUpMode: c.FollowUpMode})
}

type WireInputs struct {
	Config             *SessionEngineConfig
	Wiring             *SessionKernelWiring
	Resources          *LoadedResources
	Snap               SettingsSnapshot
	Host               HostSetup
	Kernel             KernelSetup
	Agent              *agent.Agent
	Streams            SessionStreams
	SessionPrompt      *SessionPrompt
	DigestContext      HarnessDigestContext
	ModelInfo          ModelInfo
	ModelContextWindow uint64
}

func wireSession(ctx context.Context, in WireInputs) (*AgentSession, *agent.Agent, error) {
	c, w, r, s, h, k, a, streams := in.Config, in.Wiring, in.Resources, in.Snap, in.Host, in.Kernel, in.Agent, in.Streams
	telemetryAgent := a
	k.BashNoticeAgent.Bind(a)
	if streams.SemanticRecorder != nil {
		w.Rlm.SemanticSpawn.Set(SemanticSpawnAnchor{Agent: a.Weak(), Recorder: streams.SemanticRecorder})
	}
	session, err := NewAgentSessionFromSessionArc(ctx, a, w.Session, r.Prompts, RefinementEnabled(s.RefinementSettings).Then(in.DigestContext))
	if err != nil {
		return nil, nil, err
	}
	session.SetPromptSegments(in.SessionPrompt)
	RestoreLateIpythonSentAgentMessages(w.Session, a)
	a.SetMessageEndTransform(LateIpythonSentAgentMessagesLandingTransform(w.Session))
	session.SetAutoRefine(h.AutoRefineAllowed, s.AutoRefineGates)
	session.SetAgentDir(c.AgentDir)
	session.SetUsageStore(w.RlmUsage.Store())
	session.RefinementSettings = s.RefinementSettings.Reopen()
	if !session.HarnessRefinementsEnabled() {
		session.DigestPending.Store(true)
	}
	session.SetCompactionSettings(s.Compaction)
	session.SetPlugins(h.Plugins)
	session.SetAuxiliaryModelContext(AuxiliaryModelContext{CWD: c.CWD, AgentDir: c.AgentDir})
	session.SetKernelStateProbe(NewEngineOwnedProbe(weak.Make(k.Provisioner)))
	session.SetSkills(r.Skills)
	session.SetImageModelRouter(c.ImageModelRouter)
	session.SetSemanticEdges(streams.SemanticRecorder)
	session.SetSideQuestionStreamFn(streams.SideQuestion)
	if c.ImageModelRouter != nil {
		ResetImageRouteAtAgentEnd(a, c.ImageModelRouter)
	}
	session.AdoptNextTurnRows(k.BootNoticeRows)
	h.TurnBoundary.BindRefinementsInFlight(session.RefinementsInFlight)
	h.TurnBoundary.Bind(TurnBoundaryRuntime{Agent: a, Session: w.Session, ContextWindow: positiveWindow(in.ModelContextWindow), ModelInfo: in.ModelInfo})
	return session, telemetryAgent, nil
}
func positiveWindow(v uint64) *uint64 {
	if v == 0 {
		return nil
	}
	return &v
}
func installTelemetry(ctx context.Context, c *SessionEngineConfig, w *SessionKernelWiring, h HostSetup, k KernelSetup, session *AgentSession, telemetryAgent *agent.Agent) (*SessionTelemetry, error) {
	telemetryConfig := c.Telemetry
	c.Telemetry = nil
	var telemetry *SessionTelemetry
	if telemetryConfig != nil && valueOrZero(c.RlmDepth) == 0 {
		counts := SkillCounts{SkillCount: len(k.ModelVisibleSkills), PythonSkillCount: len(k.PythonSkills)}
		installed, err := InstallSessionTelemetry(ctx, telemetryAgent, telemetryConfig, &counts, h.SessionCounters)
		if err != nil {
			return nil, err
		}
		telemetry = installed
	}
	if telemetry != nil {
		session.SetSkillTelemetry(telemetry)
		w.RlmUsage.SetTelemetry(telemetry)
	}
	return telemetry, nil
}
