package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"weak"

	"github.com/csmoke66/beehive/internal/agent"
	telemetryclient "github.com/csmoke66/beehive/internal/telemetry"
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
		if !sliceContainsString(generic, s) {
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
		handlers.Merge(*c.ExtraHostHandlers)
	}
	counters := &SessionCounters{}
	if c.Telemetry != nil && c.Telemetry.TelemetryEnabled != nil {
		counters.enabled = c.Telemetry.TelemetryEnabled.Enabled
	}
	if c.Telemetry != nil {
		m.SetUsageReport(func(string, string) { counters.Add("mcp_connector_use", 1) })
	}
	handlers.Register("harness.group_entry_created", func(HostRequestPayload) (json.RawMessage, error) {
		counters.Add("group_harness_entries_created", 1)
		return json.RawMessage("{}"), nil
	})
	m.RegisterHostHandlers(&handlers)
	boundary := NewTurnBoundaryRequests()
	boundary.SetRefinementSettings(s.RefinementSettings.Reopen())
	boundary.RegisterModelInfoHandler(&handlers, info)
	if s.CompactAgentCallable {
		boundary.RegisterCompactHandlers(&handlers, s.Compaction.KeepRecentTokens)
	}
	artifact := w.Session.GetSessionArtifactDir()
	if artifact == nil && c.ConversationLogPath != nil {
		artifact = SessionArtifactDirForLog(*c.ConversationLogPath)
	}
	local := ""
	if artifact != nil {
		local = GetLocalHarnessStateDir(*artifact)
	}
	allowed := valueOrZero(c.RlmDepth) == 0 && local != ""
	if allowed {
		boundary.RegisterRefineHandlers(&handlers)
	}
	var localDir *string
	if local != "" {
		localDir = &local
	}
	return HostSetup{plugins, &handlers, counters, boundary, artifact, localDir, allowed}, nil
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
		RegisterInProcessKernelNoticeHandlers(*c.BashNoticeWake, slot, h.Handlers)
	}
	visible := ModelVisibleSkills(r.Skills, *h.Handlers)
	python := KernelPythonSkills(visible)
	webenv, err := ResolveWebsearchEnv(ctx, m.Manager, r.Skills, s.WebSearchProvider)
	if err != nil {
		return KernelSetup{}, err
	}
	timeout := ArmCellTimeoutMS(c.Daemonless, s.PythonCellTimeoutMS)
	var onBootstrapResult KernelBootstrapResultHandler
	if c.Telemetry != nil {
		onBootstrapResult = func(stats KernelBootstrapStats) {
			if h.SessionCounters != nil {
				if stats.Cold {
					h.SessionCounters.Add("kernel_bootstrap_cold", 1)
				}
				if stats.Outcome == KernelBootstrapReady {
					h.SessionCounters.Add("kernel_bootstrap_ready", 1)
				}
				h.SessionCounters.Add("kernel_bootstrap_duration_ms", stats.DurationMS)
			}
		}
	}
	provisioner := NewIpythonKernelProvisioner(KernelProvisionerOptions{
		SessionID:               id,
		Handlers:                h.Handlers.Clone(),
		PythonSkills:            python,
		CWD:                     c.CWD,
		AgentDir:                c.AgentDir,
		ShellPath:               s.KernelShellPath,
		CommandPrefix:           s.KernelCommandPrefix,
		WebsearchEnv:            webenv,
		SessionArtifactDir:      h.SessionArtifactDir,
		CellTimeoutMS:           timeout,
		OnRestore:               onRestore,
		OnBackgroundWorkSettled: c.OnBackgroundWorkSettled,
		OnUnavailableSkills:     onUnavailable,
		OnBootstrapResult:       onBootstrapResult,
		KernelReadyGate:         c.KernelReadyGate,
	})
	tools := append([]AgentTool(nil), c.Tools...)
	found := false
	for _, t := range tools {
		if t.Name() == types.PythonToolName {
			found = true
			break
		}
	}
	if !found {
		tools = append(tools, &ToolDefinitionBridge{Definition: CreateIpythonToolDefinition(c.CWD, NewIpythonToolOptions(provisioner, c.OnLateSentAgentMessage))})
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name())
	}
	prewarmConfigured := c.PrewarmIpythonKernel != nil && *c.PrewarmIpythonKernel && valueOrZero(c.RlmDepth) == 0
	if prewarmConfigured || hasSnapshot {
		for _, name := range names {
			if name == types.PythonToolName {
				provisioner.Prewarm()
				break
			}
		}
	}
	return KernelSetup{provisioner, tools, names, visible, python, boot, slot, hasRefineSkill(visible)}, nil
}

func buildSessionPrompt(_ context.Context, c *SessionEngineConfig, r *LoadedResources, k KernelSetup, m McpSetup, info ModelInfo, log *string, artifact *string) (*SessionPrompt, error) {
	selector := info.Provider + "/" + info.ID
	prompts := LoadModelPrompts(&selector, c.AgentDir)
	if len(prompts.Errors) > 0 {
		PushBootNotice(k.BootNoticeRows, types.CustomMessage{CustomType: "model_prompt_error", Content: types.UserContent{Text: ModelPromptErrorMessage(prompts.Errors)}, Display: true, Timestamp: NowMillis(), Rest: types.NewOrderedObject()})
	}
	vision := false
	for _, input := range info.Input {
		if input == types.ModelInputImage {
			vision = true
			break
		}
	}
	files := make([][2]string, 0, len(r.AgentsFiles))
	for _, file := range r.AgentsFiles {
		files = append(files, [2]string{file.Path, file.Content})
	}
	skills := make([]PromptSkill, 0, len(k.ModelVisibleSkills))
	for _, skill := range k.ModelVisibleSkills {
		skills = append(skills, PromptSkill{Name: skill.Name, Description: skill.Description, Disabled: skill.DisableModelInvocation})
	}
	var appendPrompt *string
	if len(r.AppendSystemPrompt) > 0 {
		value := strings.Join(r.AppendSystemPrompt, "\n\n")
		appendPrompt = &value
	}
	opts := BuildSystemPromptOptions{CustomPrompt: r.SystemPrompt, ModelPromptExtras: prompts.Extras, ModelPromptParts: prompts.Parts, VisionCapable: &vision, Cwd: c.CWD, MessagesPath: log, ContextFiles: files, Skills: skills, SelectedTools: k.ActiveToolNames, AllowRecursion: c.AllowRecursion, RlmDepth: c.RlmDepth, FactoryChild: c.FactoryChild, Daemonless: c.Daemonless, CanSpawn: c.RlmSubagentHost != nil, GenericMCPServers: m.GenericServers, AppendSystemPrompt: appendPrompt}
	breakdown := SystemPromptBreakdownFor(opts)
	artifactDir := ""
	if artifact != nil {
		artifactDir = *artifact
	}
	return OpenSessionPrompt(breakdown, artifactDir)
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
		PushBootNotice(rows, SkillProblemsNotice(problems, NowMillis()))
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
	wrapped := PluginNotesOnRequest(timed, plugins, func() ToolOutputStats { return *accounting.Stats })
	return AgentStreams{wrapped, accounting, timing}, SessionStreams{side, recorder, accounting.Stats}
}
func buildAgent(c *SessionEngineConfig, s SettingsSnapshot, id string, initial agent.AgentInitialState, streams AgentStreams) (*agent.Agent, error) {
	stopAfterTurn := c.ShouldStopAfterTurn
	c.ShouldStopAfterTurn = nil
	loop := agent.NewAgent(agent.AgentOptions{SessionID: &id, InitialState: initial, StreamFn: streams.StreamFn, ToolResultLanding: streams.Accounting.Landing, MessageHistoryChanged: streams.Accounting.HistoryChanged, ConvertToLlm: InstrumentConvertToLLM(streams.RequestTiming, RefinementConvertToLLM(s.RefinementSettings.Reopen())), TransformContext: InstrumentTransformContext(streams.RequestTiming, PassThroughTransform()), ShouldStopAfterTurn: StopAfterTurnHook(c.QueuedSteeringProbe, stopAfterTurn), ShouldStopBeforeTurn: c.QueuedSteeringProbe, SteeringMode: c.SteeringMode, FollowUpMode: c.FollowUpMode})
	return loop, nil
}

type engineOwnedProbe struct {
	provisioner weak.Pointer[IpythonKernelProvisioner]
}

func (p engineOwnedProbe) HasRunningKernel() bool {
	provisioner := p.provisioner.Value()
	return provisioner != nil && provisioner.HasRunningKernel()
}
func (p engineOwnedProbe) PruneOversizedVariables(context.Context) []string {
	provisioner := p.provisioner.Value()
	if provisioner == nil {
		return nil
	}
	return provisioner.PruneOversizedVariables()
}
func (p engineOwnedProbe) ListNamespaceNames(context.Context) []string {
	provisioner := p.provisioner.Value()
	if provisioner == nil {
		return nil
	}
	names, ok := provisioner.ListNamespaceNames(nil)
	if !ok {
		return nil
	}
	return names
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
		w.Rlm.SemanticSpawn.Set(SemanticSpawnAnchor{Agent: weak.Make(a), Recorder: streams.SemanticRecorder})
		if childHost, ok := c.RlmSubagentHost.(interface{ SetSemanticEdges(*SemanticEdgeRecorder) }); ok {
			childHost.SetSemanticEdges(streams.SemanticRecorder)
		}
	}
	var digest *HarnessDigestContext
	if RefinementEnabled(s.RefinementSettings) {
		digest = &in.DigestContext
	}
	session := NewAgentSessionWithHarnessDigest(a, w.Session, r.Prompts, digest)
	if err := session.EnsureHarnessDigestContext(); err != nil {
		return nil, nil, err
	}
	session.PromptSegments = in.SessionPrompt
	RestoreLateSentAgentMessages(w.Session, a)
	lateMessages := w.Session.LateSentAgentMessages()
	a.SetMessageEndTransform(func(row agent.AgentMessage) agent.AgentMessage {
		for _, message := range lateMessages {
			AppendSentAgentMessageToToolResult(&row, message.ToolCallID, message.Message)
		}
		return row
	})
	session.SetAutoRefine(h.AutoRefineAllowed, s.AutoRefineGates)
	session.SetAgentDir(c.AgentDir)
	session.SetUsageStore(w.RlmUsage.Store())
	session.RefinementSettings = s.RefinementSettings.Reopen()
	if !session.HarnessRefinementsEnabled() {
		session.DigestPending.Store(true)
	}
	session.SetCompactionSettings(s.Compaction)
	session.SetPlugins(h.Plugins)
	session.SetAuxiliaryModelContext(&AuxiliaryModelContext{Cwd: c.CWD, AgentDir: c.AgentDir})
	session.SetKernelStateProbe(engineOwnedProbe{provisioner: weak.Make(k.Provisioner)})
	session.SetSkills(r.Skills)
	session.SetImageModelRouter(c.ImageModelRouter)
	session.SetSemanticEdges(streams.SemanticRecorder)
	session.SideQuestionStreamFn = &streams.SideQuestion
	if c.ImageModelRouter != nil {
		ResetImageRouteAtAgentEnd(a, c.ImageModelRouter)
	}
	bootRows := &CustomMessageMailbox{}
	bootRows.AppendMany(k.BootNoticeRows.Drain())
	session.AdoptNextTurnRows(bootRows)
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
		installed, err := installSessionTelemetry(ctx, telemetryAgent, telemetryConfig, counts, h.SessionCounters)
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

func installSessionTelemetry(_ context.Context, loop *agent.Agent, wiring *TelemetryWiring, counts SkillCounts, counters *SessionCounters) (*SessionTelemetry, error) {
	if wiring.TelemetryEnabled != nil && !wiring.TelemetryEnabled.Enabled() {
		return nil, nil
	}
	client, ok := wiring.Client.(*telemetryclient.TelemetryClient)
	if !ok || client == nil {
		return nil, fmt.Errorf("session telemetry requires a telemetry client")
	}
	id := loop.SessionID()
	if id == nil || *id == "" {
		return nil, fmt.Errorf("session telemetry requires a session ID")
	}
	started := telemetryclient.Properties{"session_id": *id, "skill_count": counts.SkillCount, "python_skill_count": counts.PythonSkillCount}
	client.Track("agent started", started)
	loop.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
		if event.Kind != "agent_end" {
			return nil
		}
		outcome := "success"
		if event.Aborted {
			outcome = "aborted"
		} else if event.IsError {
			outcome = "error"
		}
		client.Track("agent run completed", telemetryclient.Properties{"session_id": *id, "outcome": outcome, "duration_ms": event.ElapsedMS})
		return nil
	})
	return &SessionTelemetry{State: map[string]any{"execution_mode": wiring.ExecutionMode, "skill_count": counts.SkillCount, "python_skill_count": counts.PythonSkillCount}, counters: counters, trackPromptSegmentEdit: func() { client.Track("session prompt segments changed", telemetryclient.Properties{}) }}, nil
}
