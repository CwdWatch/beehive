package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func (e *AgentSessionEngine) configureCoreSessionFactory() error {
	auth := core.NewFileAuthStorage(e.config.AgentDir, nil)
	registry := core.NewFileModelRegistry(auth, filepath.Join(e.config.AgentDir, "models.json"))
	if loadErr := registry.GetError(); loadErr != nil {
		return fmt.Errorf("load model registry: %s", *loadErr)
	}
	e.requestAuthMu.Lock()
	e.requestAuth = auth
	e.requestAuthMu.Unlock()
	e.SetModelRegistry(registry)
	e.SetCoreSessionFactory(e.ResolveModel, e.buildCoreSession)
	e.SetModelApply(func(model types.Model, _ string) error {
		e.SetProviderTargetModel(&model)
		return nil
	})
	return nil
}

func (e *AgentSessionEngine) buildCoreSession(ctx context.Context, model types.Model) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	agentModel, ok := core.JSONRoundTrip[types.Model, core.Model](model)
	if !ok {
		return nil, fmt.Errorf("model conversion failed")
	}
	if e.children != nil {
		e.children.SetModel(model.Provider + "/" + model.ID)
	}
	if e.config.SessionDir != nil && *e.config.SessionDir != "" {
		if err := os.MkdirAll(*e.config.SessionDir, 0700); err != nil {
			return nil, fmt.Errorf("create session directory: %w", err)
		}
	}
	slot := &core.ProviderTargetSlot{Value: func() *core.ProviderTarget {
		target := e.RestoredPrimaryTarget(model)
		return &target
	}()}
	e.setProviderTargetSlot(slot)
	e.SetProviderTargetModel(&model)
	stream := core.SwitchableStreamFnWithLiveAuth(slot, func(model *types.Model) core.ResolvedRequestAuth {
		if model == nil {
			message := "request model is unavailable"
			return core.ResolvedRequestAuth{Error: &message}
		}
		return e.ResolveRequestAuth(*model)
	})

	sessionFile := e.SessionFile()
	manager := core.NewSessionManager(e.config.CWD)
	if sessionFile != nil && *sessionFile != "" {
		manager.SetSessionFile(*sessionFile, nil)
	}
	inboxDir := ""
	if sessionFile != nil {
		if dir := core.SessionArtifactDirForLog(*sessionFile); dir != nil {
			inboxDir = *dir
		}
	}
	resources := e.CreateResources()
	depth := e.rlmDepth.Load()
	factoryChild := e.factoryChild.Load()
	thinking := core.ThinkingLevel(e.EffectiveThinkingLevel())
	prewarmKernel := true
	var childHost core.RlmSubagentHost
	if e.children != nil {
		childHost = e.children
	}
	var usageStore core.RlmChildUsageStore
	if store, ok := e.rlmUsageStore.(core.RlmChildUsageStore); ok {
		usageStore = store
	}
	callbacks := e.WorkerCallbacks()
	if callbacks.PersistModelUsage != nil {
		usageStore = &workerModelUsageStore{RlmChildUsageStore: core.NewSessionUsageStore(manager), persist: callbacks.PersistModelUsage}
	}
	var lateAgentMessage core.LateSentAgentMessageHandler
	if callbacks.LateAgentMessage != nil {
		lateAgentMessage = func(callID string, message core.KernelSentAgentMessage) {
			callbacks.LateAgentMessage(callID, message.Message)
		}
	}
	var cronWiring *core.KernelCronWiring
	if wiring := e.config.CronStore; wiring != nil {
		sessionPath := ""
		if sessionFile != nil {
			sessionPath = *sessionFile
		}
		activeSessionID := ""
		if e.config.SupervisorLink != nil {
			activeSessionID = e.config.SupervisorLink.ActiveSessionID
		}
		cronWiring = &core.KernelCronWiring{
			Store:        wiring.Store,
			Binding:      &core.KernelCronBinding{ActiveSessionID: activeSessionID, SessionID: manager.SessionID(), SessionFile: sessionPath, CWD: e.config.CWD},
			MutationHook: core.CronMutationHook(wiring.MutationHook),
		}
	}
	return core.CreateSession(ctx, &core.SessionEngineConfig{
		CWD:                       e.config.CWD,
		AgentDir:                  e.config.AgentDir,
		Model:                     &agentModel,
		ThinkingLevel:             &thinking,
		StreamFn:                  stream,
		CustomSystemPrompt:        resources.SystemPrompt,
		PromptGuidelines:          resources.AppendSystemPrompt,
		SessionManager:            manager,
		ConversationLogPath:       sessionFile,
		AdditionalSkillPaths:      resources.Skills,
		AdditionalPromptPaths:     resources.PromptTemplates,
		ExtraHostHandlers:         e.ExtraHostHandlers(),
		RlmSubagentHost:           childHost,
		RlmUsageStore:             usageStore,
		ProgressNoteEmit:          e.rlmProgressNoteEmit,
		RlmDepth:                  &depth,
		FactoryChild:              factoryChild,
		ModelInfo:                 &model,
		PrewarmIpythonKernel:      &prewarmKernel,
		CronStore:                 cronWiring,
		QueuedSteeringProbe:       e.config.QueuedSteeringProbe,
		ShouldStopAfterTurn:       promptCompactionBoundary,
		QueuedGoalContextPurge:    e.goalQueuePurge,
		Inbox:                     e.sessionInboxForDir(inboxDir),
		OnLateSentAgentMessage:    lateAgentMessage,
		Daemonless:                false,
		DeferInitialHarnessDigest: true,
		Telemetry:                 e.sessionTelemetryWiring(resources),
		SemanticEdges:             e.BuildWiring().SemanticEdges,
	})
}

func (e *AgentSessionEngine) sessionInboxForDir(dir string) *core.SessionInbox {
	e.inboxMu.Lock()
	inbox := e.inbox
	if dir == "" {
		if inbox == nil {
			inbox = core.OpenSessionInbox("")
		}
	} else {
		inbox = core.OpenOrReuseSessionInbox(inbox, dir)
	}
	e.inbox = inbox
	hook := e.inboxReadHook
	e.inboxMu.Unlock()
	if hook != nil {
		inbox.SetReadHook(hook)
	}
	return inbox
}

func (e *AgentSessionEngine) fauxScriptModel() (types.Model, error) {
	e.fauxModelOnce.Do(func() {
		if e.config.FauxScript == nil {
			e.fauxModelErr = fmt.Errorf("faux script is not configured")
			return
		}
		model, err := fauxModelFromScript(*e.config.FauxScript)
		if err != nil {
			e.fauxModelErr = fmt.Errorf("register faux provider from script: %w", err)
			return
		}
		e.fauxModel = &model
	})
	if e.fauxModel == nil {
		if e.fauxModelErr != nil {
			return types.Model{}, e.fauxModelErr
		}
		return types.Model{}, fmt.Errorf("faux model is not configured")
	}
	return *e.fauxModel, nil
}

// sessionTelemetryWiring is the session's telemetry wiring unless telemetry is disabled for it.
func (e *AgentSessionEngine) sessionTelemetryWiring(resources CreateSessionResources) *core.TelemetryWiring {
	if e.config.TelemetryDisabled != nil && *e.config.TelemetryDisabled {
		return nil
	}
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(e.CWD(), e.config.AgentDir))
	return &core.TelemetryWiring{Client: core.BuildTelemetryClient(settings, e.config.AgentDir), ExecutionMode: resources.ExecutionMode, TelemetryEnabled: core.TelemetryEnabledSwitch(e.CWD(), e.config.AgentDir)}
}
