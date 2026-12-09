package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/daemon"
	"github.com/csmoke66/beehive/internal/types"
)

// PrintRuntime assembles the session engine used by print, JSON, RPC, and ACP modes.
type PrintRuntime struct{}

func (PrintRuntime) Run(options RunOptions) (int, error) {
	if options.ListModels != nil {
		search := ""
		if *options.ListModels != nil {
			search = **options.ListModels
		}
		return RunListModels(search), nil
	}
	var code int
	var err error
	switch options.AppMode {
	case AppModePrint, AppModeJson:
		code, err = runPrintMode(&options)
	case AppModeInteractive:
		err = runWebCommandWith(interactiveWebOptions(options))
	case AppModeDaemon:
		code, err = RunDaemonMode(options.DaemonSocket)
	case AppModeRpc:
		code, err = runRPCMode(&options)
	case AppModeAcp:
		code, err = runAcpMode(&options)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", err)
		return 1, nil
	}
	return code, nil
}

// HeadlessEmbedding identifies the owner of per-engine callbacks and resources.
type HeadlessEmbedding struct {
	Kind            HeadlessEmbeddingKind
	Node            *InlineSessionNode
	Child           *ChildEngineOverrides
	KernelReadyGate *core.KernelReadyGate
}

type HeadlessEmbeddingKind uint8

const (
	HeadlessEmbeddingRoot HeadlessEmbeddingKind = iota
	HeadlessEmbeddingChild
	HeadlessEmbeddingRPC
)

type ChildEngineOverrides struct {
	Node                    *InlineSessionNode
	Lane                    ChildLane
	Thinking                types.ModelThinkingLevel
	SemanticParentSessionID *string
	SpawnedByRequestID      *string
	FactoryChild            bool
}

type ChildLane struct {
	Real *types.Model
	Faux *FauxChildQueue
}

type HeadlessEmbeddingFields struct {
	RlmSubagentHost        core.RlmSubagentHost
	ExtraHostHandlers      *core.HostRequestHandlers
	RlmDepth               *uint32
	FactoryChild           bool
	BashWake               core.BashNoticeWake
	RPCBashWake            chan struct{}
	OnLateSentAgentMessage func(string, core.KernelSentAgentMessage)
	KernelReadyGate        *core.KernelReadyGate
}

type HeadlessEngine struct {
	Engine         *core.SessionEngine
	Model          types.Model
	APIKey         *string
	ProviderTarget *core.ProviderTargetSlot
	RPCBashWake    chan struct{}
}

func headlessEmbeddingFields(embedding HeadlessEmbedding) HeadlessEmbeddingFields {
	fields := HeadlessEmbeddingFields{KernelReadyGate: embedding.KernelReadyGate}
	var node *InlineSessionNode
	switch embedding.Kind {
	case HeadlessEmbeddingRoot:
		node = embedding.Node
	case HeadlessEmbeddingChild:
		if embedding.Child != nil {
			node = embedding.Child.Node
			fields.FactoryChild = embedding.Child.FactoryChild
			if node != nil {
				depth := node.Depth
				fields.RlmDepth = &depth
			}
		}
	case HeadlessEmbeddingRPC:
		fields.RPCBashWake = make(chan struct{}, 1)
	}
	if node == nil {
		fields.BashWake = func() {
			if fields.RPCBashWake != nil {
				select {
				case fields.RPCBashWake <- struct{}{}:
				default:
				}
			}
		}
		return fields
	}
	host, handlers := inlineSubagentWiring(node)
	fields.RlmSubagentHost = host
	fields.ExtraHostHandlers = handlers
	fields.BashWake = node.notifyActivity
	fields.OnLateSentAgentMessage = lateSentAgentMessageSink(node)
	return fields
}

func buildHeadlessEngineParts(ctx context.Context, options *RunOptions, executionMode string, lease **daemon.SessionLease) (*HeadlessEngine, error) {
	manager, openedLease, err := selectSessionManagerWithLease(options)
	if err != nil {
		return nil, err
	}
	if lease != nil {
		*lease = openedLease
	}
	faux, err := fauxScriptEnv()
	if err != nil {
		return nil, err
	}
	return buildEngine(ctx, options, faux, manager, executionMode, HeadlessEmbedding{Kind: HeadlessEmbeddingRPC})
}

func rpcEngineFactory(options *RunOptions) daemon.RPCEngineFactory {
	return func(ctx context.Context, request daemon.RPCEngineRequest) (*daemon.RPCEngineHandle, error) {
		replacement := *options
		replacement.Config = options.Config
		replacement.Session = options.Session
		replacement.Session.ContinueRecent = false
		replacement.Session.ResumeBare = false
		replacement.Session.Resume = nil
		replacement.Session.Fork = nil
		cwd := options.Config.Cwd
		if request.CWD != nil {
			cwd = *request.CWD
		}
		replacement.Config.Cwd = cwd
		sessionDir := replacementSessionDir(&replacement)
		var err error
		var manager *core.SessionManager
		var lease *daemon.SessionLease
		switch request.Kind {
		case "new":
			manager = core.Persisted(cwd, sessionDir)
			if request.ParentSession != nil {
				manager.NewSession(core.NewSessionOptions{ParentSession: request.ParentSession})
			}
			path := manager.GetSessionFile()
			if path == nil {
				return nil, fmt.Errorf("new RPC session has no session file")
			}
			lease, err = daemon.AcquireRuntimeSessionLease(*path, replacement.Config.AgentDir)
		case "open":
			if !request.ReuseLease {
				lease, err = sessionOpenGuard(&replacement, request.SessionPath)
			}
			if err == nil {
				var openedCWD string
				openedCWD, err = storedSessionCWD(request.SessionPath, cwd, request.CWD != nil)
				if err == nil {
					replacement.Config.Cwd = openedCWD
					manager = core.OpenSession(openedCWD, sessionDir, request.SessionPath)
				}
			}
		default:
			return nil, fmt.Errorf("unknown RPC engine request kind %q", request.Kind)
		}
		if err != nil {
			if lease != nil {
				lease.Release()
			}
			return nil, err
		}
		faux, err := fauxScriptEnv()
		if err != nil {
			if lease != nil {
				lease.Release()
			}
			return nil, err
		}
		engine, err := buildEngine(ctx, &replacement, faux, manager, string(AppModeRpc), HeadlessEmbedding{Kind: HeadlessEmbeddingRPC, KernelReadyGate: request.ReadyGate})
		if err != nil {
			if lease != nil {
				lease.Release()
			}
			return nil, err
		}
		return &daemon.RPCEngineHandle{Engine: engine.Engine, Model: engine.Model, APIKey: engine.APIKey, ProviderTarget: engine.ProviderTarget, BashWake: engine.RPCBashWake, SessionLease: lease}, nil
	}
}

func runAcpMode(options *RunOptions) (int, error) {
	socketPath := ResolveSocketPath(options.DaemonSocket)
	if err := EnsureDaemonRunning(context.Background(), socketPath, options.Config.Cwd); err != nil {
		return 1, err
	}
	actualCWD, createCommand, err := daemonAcpCreate(options)
	if err != nil {
		return 1, err
	}
	return daemon.RunDaemonAttachedACPMode(daemon.DaemonAcpOptions{
		SocketPath:     socketPath,
		ActualCwd:      actualCWD,
		ProductVersion: PackagedVersion(),
		CreateCommand:  createCommand,
		ClientOwned:    options.Session.NoSession,
	})
}

func daemonAcpCreate(options *RunOptions) (string, types.DaemonCommand, error) {
	config := options.Config
	sessionDir := replacementSessionDir(options)
	cwd := config.Cwd
	var sessionPath *string
	lifecycle := types.DaemonSessionLifecycleResident
	if options.Session.NoSession {
		lifecycle = types.DaemonSessionLifecycleClientOwned
	} else {
		selected, err := selectHeadlessSession(options)
		if err != nil {
			return "", types.DaemonCommand{}, err
		}
		switch selected.kind {
		case headlessSessionFork:
			manager, err := core.ForkFrom(selected.path, config.Cwd, sessionDir)
			if err != nil {
				return "", types.DaemonCommand{}, err
			}
			sessionPath = manager.GetSessionFile()
		case headlessSessionOpen:
			openedCWD, err := storedSessionCWD(selected.path, config.Cwd, options.Session.CwdFromFlag)
			if err != nil {
				return "", types.DaemonCommand{}, err
			}
			cwd = openedCWD
			sessionPath = &selected.path
		case headlessSessionFresh:
		default:
			return "", types.DaemonCommand{}, fmt.Errorf("unknown headless session selection")
		}
	}
	createConfig := types.NewOrderedObject()
	put := func(object *types.OrderedObject, key string, value any) error {
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		object.Set(key, encoded)
		return nil
	}
	putConfig := func(key string, value any) error { return put(&createConfig, key, value) }
	for _, field := range []struct {
		key   string
		value any
	}{{"cwd", cwd}, {"sessionDir", sessionDir}, {"executionMode", "acp"}} {
		if err := putConfig(field.key, field.value); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create config: %w", err)
		}
	}
	for _, field := range []struct {
		key   string
		value *string
	}{{"provider", config.Provider}, {"model", config.Model}} {
		if field.value != nil {
			if err := putConfig(field.key, *field.value); err != nil {
				return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create config: %w", err)
			}
		}
	}
	if config.Thinking != nil {
		if err := putConfig("thinking", *config.Thinking); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create config: %w", err)
		}
	}
	if config.SystemPrompt != nil {
		if err := putConfig("systemPrompt", *config.SystemPrompt); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create config: %w", err)
		}
	}
	if len(config.AppendSystemPrompt) > 0 {
		if err := putConfig("appendSystemPrompt", config.AppendSystemPrompt); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create config: %w", err)
		}
	}
	for _, field := range []struct {
		key   string
		paths []string
	}{{"skills", config.Skills}, {"promptTemplates", config.PromptTemplates}} {
		if len(field.paths) > 0 {
			if err := putConfig(field.key, field.paths); err != nil {
				return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create config: %w", err)
			}
		}
	}
	if config.Autonomous != nil {
		if err := putConfig("autonomous", AutonomousRuntimeConfig(*config.Autonomous)); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create config: %w", err)
		}
	}
	if script, ok := os.LookupEnv("BEEHIVE_FAUX_SCRIPT"); ok {
		if err := putConfig("script", script); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create config: %w", err)
		}
	}
	if childScript, ok := os.LookupEnv("BEEHIVE_FAUX_CHILD_SCRIPT"); ok {
		if err := putConfig("childScript", childScript); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create config: %w", err)
		}
	}
	configRaw, err := json.Marshal(createConfig)
	if err != nil {
		return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create config: %w", err)
	}
	command := types.NewOrderedObject()
	if err := put(&command, "type", "create"); err != nil {
		return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create command: %w", err)
	}
	if sessionPath != nil {
		if err := put(&command, "sessionPath", *sessionPath); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create command: %w", err)
		}
	}
	if options.Session.NoSession {
		if err := put(&command, "noSession", true); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create command: %w", err)
		}
	}
	if err := put(&command, "config", json.RawMessage(configRaw)); err != nil {
		return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create command: %w", err)
	}
	if disabled := CreateTelemetryDisabled(config); disabled != nil {
		if err := put(&command, "telemetryDisabled", *disabled); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create command: %w", err)
		}
	}
	if err := put(&command, "lifecycle", lifecycle); err != nil {
		return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create command: %w", err)
	}
	if launchEnv := types.CollectProcessLaunchEnv(); len(launchEnv) > 0 {
		if err := put(&command, "launchEnv", launchEnv); err != nil {
			return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create command: %w", err)
		}
	}
	commandRaw, err := json.Marshal(command)
	if err != nil {
		return "", types.DaemonCommand{}, fmt.Errorf("encode ACP create command: %w", err)
	}
	return cwd, types.DaemonCommand{Type: "create", Raw: commandRaw}, nil
}

func runRPCMode(options *RunOptions) (int, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	return rpcModeMain(ctx, options)
}

func rpcModeMain(ctx context.Context, options *RunOptions) (int, error) {
	var lease *daemon.SessionLease
	defer func() {
		if lease != nil {
			lease.Release()
		}
	}()
	engine, err := buildHeadlessEngineParts(ctx, options, string(AppModeRpc), &lease)
	if err != nil {
		return 0, err
	}
	if goal := options.Config.InitialGoal; goal != nil {
		var budget *uint64
		if goal.TokenBudget != nil {
			value := uint64(*goal.TokenBudget)
			budget = &value
		}
		if _, err := engine.Engine.SeedInitialGoal(goal.Objective, budget); err != nil {
			return 0, err
		}
	}
	var autonomous *core.AgentAutonomousConfig
	if options.Config.Autonomous != nil {
		value := AutonomousRuntimeConfig(*options.Config.Autonomous)
		autonomous = &value
	}
	return daemon.RunRPCMode(ctx, daemon.RPCOptions{
		Engine:        &daemon.RPCEngineHandle{Engine: engine.Engine, Model: engine.Model, APIKey: engine.APIKey, ProviderTarget: engine.ProviderTarget, BashWake: engine.RPCBashWake, SessionLease: lease},
		EngineFactory: rpcEngineFactory(options), CWD: options.Config.Cwd, AgentDir: options.Config.AgentDir, AutonomousConfig: autonomous,
	})
}

func runPrintMode(options *RunOptions) (int, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var lease *daemon.SessionLease
	code, err := printModeMain(ctx, options, &lease)
	if lease != nil {
		lease.Release()
	}
	return code, err
}

func printModeMain(ctx context.Context, options *RunOptions, lease **daemon.SessionLease) (int, error) {
	manager, openedLease, err := selectSessionManagerWithLease(options)
	if err != nil {
		return 0, err
	}
	*lease = openedLease
	if manager == nil {
		manager = core.InMemory(options.Config.Cwd)
	}
	faux, err := fauxScriptEnv()
	if err != nil {
		return 0, err
	}
	root := rootNode(options, manager, faux)
	headless, err := buildEngine(ctx, options, faux, manager, string(options.AppMode), HeadlessEmbedding{Kind: HeadlessEmbeddingRoot, Node: root})
	if err != nil {
		return 0, err
	}
	engine := headless.Engine
	model := headless.Model
	adoptBuiltEngine(root, engine, &model)
	if goal := options.Config.InitialGoal; goal != nil {
		var budget *uint64
		if goal.TokenBudget != nil {
			value := uint64(*goal.TokenBudget)
			budget = &value
		}
		if _, err := engine.SeedInitialGoal(goal.Objective, budget); err != nil {
			return 0, err
		}
	}
	exit, runErr := runPromptsAndEmit(ctx, engine, headless.Model, headless.APIKey, options, root)
	disposeInlineSubagents(root)
	if disposeErr := engine.DisposeKernel(context.Background()); runErr == nil && disposeErr != nil {
		runErr = disposeErr
	}
	return exit, runErr
}

func buildEngine(ctx context.Context, options *RunOptions, faux map[string]any, manager *core.SessionManager, executionMode string, embedding HeadlessEmbedding) (*HeadlessEngine, error) {
	if manager == nil {
		manager = core.InMemory(options.Config.Cwd)
	}
	if faux != nil {
		return buildFauxEngineWith(ctx, options, faux, manager, executionMode, embedding)
	}
	return buildHeadlessEngineWith(ctx, options, manager, executionMode, embedding)
}

func headlessSemanticIdentity(manager *core.SessionManager, embedding HeadlessEmbedding) *core.SemanticEdgeIdentity {
	identity := &core.SemanticEdgeIdentity{SessionID: manager.SessionID()}
	var childDir *string
	if embedding.Kind == HeadlessEmbeddingChild && embedding.Child != nil {
		child := embedding.Child
		if child.Node != nil {
			childDir = &child.Node.SessionDir
		}
		identity.ParentSessionID = child.SemanticParentSessionID
		identity.SpawnedByRequestID = child.SpawnedByRequestID
	}
	identity.LedgerPath = core.SemanticEdgeLedgerPath(childDir, manager.GetSessionArtifactDir())
	return identity
}

func buildHeadlessEngineWith(ctx context.Context, options *RunOptions, manager *core.SessionManager, executionMode string, embedding HeadlessEmbedding) (*HeadlessEngine, error) {
	cwd, agentDir := options.Config.Cwd, options.Config.AgentDir
	authStorage := core.NewFileAuthStorage(agentDir, nil)
	registry := core.NewFileModelRegistry(authStorage, filepath.Join(agentDir, "models.json"))
	settings := core.CreateSettingsManager(cwd, agentDir)
	allModels := registry.GetAvailable()
	var model types.Model
	if embedding.Kind == HeadlessEmbeddingChild {
		if embedding.Child == nil {
			return nil, fmt.Errorf("child engine overrides are missing")
		}
		if embedding.Child.Lane.Faux != nil {
			return nil, fmt.Errorf("a scripted child builds through the faux engine")
		}
		if embedding.Child.Lane.Real == nil {
			return nil, fmt.Errorf("child engine requires a real-model lane")
		}
		model = *embedding.Child.Lane.Real
	} else {
		var err error
		model, err = selectHeadlessModel(options, manager, registry, settings, allModels)
		if err != nil {
			return nil, err
		}
	}
	resolved := registry.GetAPIKeyAndHeaders(&model, model.Headers)
	if resolved.Error != nil && options.Config.ApiKey == nil {
		return nil, fmt.Errorf("%s", *resolved.Error)
	}
	apiKey := resolved.APIKey
	if options.Config.ApiKey != nil {
		apiKey = options.Config.ApiKey
	}
	serviceTier := settings.GetDefaultServiceTier()
	var serviceTierPtr *types.ServiceTier
	if serviceTier != "" {
		serviceTierPtr = &serviceTier
	}
	providerTarget := &core.ProviderTargetSlot{Value: &core.ProviderTarget{APIKey: apiKey, Model: model, ServiceTier: serviceTierPtr, Headers: resolved.Headers}}
	authResolver := func(requestModel *types.Model) core.ResolvedRequestAuth {
		current := registry.GetAPIKeyAndHeaders(requestModel, requestModel.Headers)
		if options.Config.ApiKey != nil {
			current.APIKey = options.Config.ApiKey
		}
		return current
	}
	var streamFn agent.StreamFn
	var imageRouter *core.ImageModelRouter
	var thinking types.ModelThinkingLevel
	if embedding.Kind == HeadlessEmbeddingChild {
		streamFn = core.SwitchableStreamFn(providerTarget)
		thinking = embedding.Child.Thinking
	} else {
		armedTarget := &core.ProviderTargetSlot{}
		streamFn = routeAuthoritativeStreamFn(providerTarget, armedTarget, authResolver)
		imageRouter = headlessImageModelRouter(ctx, providerTarget, armedTarget, cwd, agentDir, model, registry, settings)
		thinking = resolveThinkingLevel(options, settings, &model)
	}
	agentModel, ok := core.JSONRoundTrip[types.Model, agent.Model](model)
	if !ok {
		return nil, fmt.Errorf("failed to convert model registry entry to agent model")
	}
	agentThinking := core.MapThinkingLevel(thinking)
	fields := headlessEmbeddingFields(embedding)
	var bashWake *core.BashNoticeWake
	if fields.BashWake != nil {
		bashWake = &fields.BashWake
	}
	mode := executionMode
	if options.Config.ExecutionMode != nil {
		mode = string(*options.Config.ExecutionMode)
	}
	var telemetry *core.TelemetryWiring
	if !options.Config.TelemetryDisabled && (embedding.Kind == HeadlessEmbeddingRoot || embedding.Kind == HeadlessEmbeddingRPC) {
		telemetry = &core.TelemetryWiring{Client: core.BuildTelemetryClient(settings, agentDir), ExecutionMode: &mode, TelemetryEnabled: core.TelemetryEnabledSwitch(cwd, agentDir)}
	}
	steering := agent.QueueAll
	if settings.GetSteeringMode() == core.QueueModeOneAtATime {
		steering = agent.QueueOneAtATime
	}
	followUp := agent.QueueAll
	if settings.GetFollowUpMode() == core.QueueModeOneAtATime {
		followUp = agent.QueueOneAtATime
	}
	engine, err := core.CreateSession(ctx, &core.SessionEngineConfig{
		CWD: cwd, AgentDir: agentDir, Model: &agentModel, ThinkingLevel: &agentThinking,
		StreamFn: streamFn, CustomSystemPrompt: options.Config.SystemPrompt, PromptGuidelines: options.Config.AppendSystemPrompt,
		SessionManager: manager, ExtraHostHandlers: fields.ExtraHostHandlers, RlmSubagentHost: fields.RlmSubagentHost,
		RlmDepth: fields.RlmDepth, FactoryChild: fields.FactoryChild, Daemonless: true, ModelInfo: &model,
		Telemetry: telemetry, SteeringMode: &steering, FollowUpMode: &followUp, BashNoticeWake: bashWake,
		KernelReadyGate: fields.KernelReadyGate, OnLateSentAgentMessage: fields.OnLateSentAgentMessage,
		AdditionalSkillPaths: options.Config.Skills, AdditionalPromptPaths: options.Config.PromptTemplates,
		ImageModelRouter: imageRouter, SemanticEdges: headlessSemanticIdentity(manager, embedding),
	})
	if err != nil {
		return nil, err
	}
	return &HeadlessEngine{Engine: engine, Model: model, APIKey: apiKey, ProviderTarget: providerTarget, RPCBashWake: fields.RPCBashWake}, nil
}

func selectHeadlessModel(options *RunOptions, manager *core.SessionManager, registry *core.ModelRegistry, settings *core.SettingsManager, available []types.Model) (types.Model, error) {
	provider := options.Config.Provider
	if model := options.Config.Model; model != nil {
		resolved := core.ResolveCLIModel(provider, *model, available)
		if resolved.Error != nil {
			return types.Model{}, errors.New(*resolved.Error)
		}
		if resolved.Model != nil {
			return *resolved.Model, nil
		}
		return types.Model{}, errors.New("No matching model found.")
	}
	if manager != nil {
		active := manager.ActiveContext()
		if active.Model != nil && len(active.Messages) > 0 {
			priorProvider, priorID := active.Model[0], active.Model[1]
			if model := core.FindSessionModel(registry, priorProvider, priorID); model != nil {
				return *model, nil
			}
			fmt.Fprintf(os.Stderr, "Could not restore model %s/%s\n", priorProvider, priorID)
		}
	}
	savedProvider := settings.GetDefaultProvider()
	savedModel := settings.GetDefaultModel()
	if savedModel != nil && (provider == nil || savedProvider != nil && strings.EqualFold(*provider, *savedProvider)) {
		scope := savedProvider
		if provider != nil {
			scope = provider
		}
		for _, model := range available {
			if (scope == nil || strings.EqualFold(*scope, model.Provider)) &&
				(strings.EqualFold(*savedModel, model.ID) || strings.EqualFold(*savedModel, model.Provider+"/"+model.ID)) {
				return model, nil
			}
		}
		return types.Model{}, fmt.Errorf("Configured default model %q is unavailable. Check settings.json, models.json, and provider authentication.", *savedModel)
	}
	candidates := available
	if provider != nil {
		candidates = nil
		for _, model := range available {
			if strings.EqualFold(*provider, model.Provider) {
				candidates = append(candidates, model)
			}
		}
	}
	if model := core.FindPreferredDefaultModel(candidates); model != nil {
		return *model, nil
	}
	if len(candidates) > 0 {
		return candidates[0], nil
	}
	if provider != nil {
		return types.Model{}, fmt.Errorf("No available models for provider %q. Check models.json and provider authentication.", *provider)
	}
	return types.Model{}, errors.New("No authenticated models available. Configure a provider or select a model explicitly.")
}

func resolveThinkingLevel(options *RunOptions, settings *core.SettingsManager, model *types.Model) types.ModelThinkingLevel {
	requested := types.ModelThinkingLevel("medium")
	if level := settings.GetDefaultThinkingLevel(); level != nil {
		requested = types.ModelThinkingLevel(*level)
	}
	if options.Config.Thinking != nil {
		requested = types.ModelThinkingLevel(*options.Config.Thinking)
	}
	return ai.ClampThinkingLevel(model, requested)
}

func routeAuthoritativeStreamFn(providerTarget, armedTarget *core.ProviderTargetSlot, resolver core.LiveAuthResolver) agent.StreamFn {
	return func(ctx context.Context, model agent.Model, conversation agent.LlmContext, options agent.StreamRequestOptions) (agent.ModelStream, error) {
		armedTarget.RLock()
		target := armedTarget.Value
		armedTarget.RUnlock()
		if target == nil {
			providerTarget.RLock()
			target = providerTarget.Value
			providerTarget.RUnlock()
		}
		if target == nil {
			return nil, fmt.Errorf("provider target is unavailable")
		}
		snapshot := &core.ProviderTargetSlot{Value: target}
		return core.SwitchableStreamFnWithLiveAuth(snapshot, resolver)(ctx, model, conversation, options)
	}
}

func headlessImageModelRouter(ctx context.Context, providerTarget, armedTarget *core.ProviderTargetSlot, cwd, agentDir string, initialModel types.Model, registry *core.ModelRegistry, settings *core.SettingsManager) *core.ImageModelRouter {
	type armedRouteState struct {
		sync.Mutex
		from, to *core.ProviderTarget
	}
	state := &armedRouteState{}
	pluginHost := core.NewPluginHost(&cwd)
	usage := core.NewPlanUsageSource(agentDir)
	return &core.ImageModelRouter{
		Decide: func(hasImages bool, thinking string) (any, error) {
			state.Lock()
			sessionModel := initialModel
			if state.from != nil {
				sessionModel = state.from.Model
			} else {
				providerTarget.RLock()
				if providerTarget.Value != nil {
					sessionModel = providerTarget.Value.Model
				}
				providerTarget.RUnlock()
			}
			state.Unlock()
			if sessionModel.Provider == core.PluginProvider {
				all := registry.GetAvailable()
				policy := daemon.LoadModelAllowlist(cwd, agentDir)
				available := make([]*types.Model, 0, len(all))
				for i := range all {
					if all[i].Provider == core.PluginProvider || !policy.AllowsModel(all[i].Provider, all[i].ID) {
						continue
					}
					model := all[i]
					available = append(available, &model)
				}
				turn := core.RouteTurnFacts{Session: core.RouteSession{CWD: cwd}, Turn: core.RouteTurn{EstimatedInputTokens: 0, HasImages: hasImages}, ThinkingLevel: types.ModelThinkingLevel(thinking)}
				return core.ResolvePluginRoute(ctx, pluginHost, usage, &sessionModel, available, turn)
			}
			if !hasImages {
				return nil, nil
			}
			all := registry.GetAvailable()
			resolvable := make(map[string]struct{}, len(all))
			for i := range all {
				model := &all[i]
				if registry.GetAPIKeyAndHeaders(model, model.Headers).OK {
					resolvable[model.Provider+"\x00"+model.ID] = struct{}{}
				}
			}
			return core.ResolveImageModelOverride(core.ImageModelRoutingInputs{
				SessionModel: &sessionModel, ThinkingLevel: types.ModelThinkingLevel(thinking), ImageModelReference: settings.GetImageModel(),
				AvailableModels: all, BlockImages: settings.GetBlockImages(),
				HasConfiguredAuth: func(model *types.Model) bool { _, ok := resolvable[model.Provider+"\x00"+model.ID]; return ok },
			})
		},
		SwapTarget: func(route any) {
			state.Lock()
			defer state.Unlock()
			if route != nil {
				resolved, ok := route.(*core.ResolvedImageModel)
				if !ok {
					return
				}
				providerTarget.Lock()
				defer providerTarget.Unlock()
				if state.from == nil && providerTarget.Value != nil {
					original := *providerTarget.Value
					state.from = &original
				}
				auth := registry.GetAPIKeyAndHeaders(&resolved.Model, resolved.Model.Headers)
				target := core.ProviderTarget{APIKey: auth.APIKey, Model: resolved.Model, ServiceTier: resolved.ServiceTier, Headers: auth.Headers}
				state.to = &target
				providerTarget.Value = &target
				armedTarget.Lock()
				armedTarget.Value = &target
				armedTarget.Unlock()
				return
			}
			from, routed := state.from, state.to
			state.from, state.to = nil, nil
			providerTarget.Lock()
			defer providerTarget.Unlock()
			current := providerTarget.Value
			stillRouted := current == nil || routed == nil || (current.Model.Provider == routed.Model.Provider && current.Model.ID == routed.Model.ID && reflect.DeepEqual(current.ServiceTier, routed.ServiceTier) && reflect.DeepEqual(current.APIKey, routed.APIKey) && reflect.DeepEqual(current.Headers, routed.Headers))
			if stillRouted {
				if from != nil {
					providerTarget.Value = from
				} else if current != nil {
					providerTarget.Value = current
				}
			}
			armedTarget.Lock()
			armedTarget.Value = nil
			armedTarget.Unlock()
		},
	}
}
func sessionHeaderJSON(engine *core.SessionEngine) (string, bool) {
	header := engine.Session.Session.GetHeader()
	if header == nil {
		return "", false
	}
	object := types.NewOrderedObject()
	put := func(key string, value any) bool {
		encoded, err := json.Marshal(value)
		if err != nil {
			return false
		}
		object.Set(key, encoded)
		return true
	}
	if !put("type", "session") {
		return "", false
	}
	if header.Version != nil && !put("version", header.Version) {
		return "", false
	}
	if !put("id", header.ID) || !put("timestamp", header.Timestamp) || !put("cwd", header.Cwd) {
		return "", false
	}
	if header.ParentSession != nil && !put("parentSession", header.ParentSession) {
		return "", false
	}
	if header.RlmDepth != nil && !put("rlmDepth", header.RlmDepth) {
		return "", false
	}
	if header.Git != nil && !put("git", header.Git) {
		return "", false
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func slimAssistantMessageEvent(event *agent.AssistantMessageEvent) (map[string]any, bool) {
	if event == nil {
		return nil, false
	}
	value := map[string]any{"contentIndex": event.ContentIndex}
	switch event.Kind {
	case "textStart":
		value["type"] = "text_start"
	case "textDelta":
		value["type"] = "text_delta"
		value["delta"] = event.Delta
	case "textEnd":
		value["type"] = "text_end"
		value["content"] = event.Content
	case "thinkingStart":
		value["type"] = "thinking_start"
	case "thinkingDelta":
		value["type"] = "thinking_delta"
		value["delta"] = event.Delta
	case "thinkingEnd":
		value["type"] = "thinking_end"
		content := ""
		if event.Partial != nil && event.ContentIndex >= 0 && event.ContentIndex < len(event.Partial.Content) {
			block := event.Partial.Content[event.ContentIndex]
			if block.Thinking != nil {
				content = block.Thinking.Thinking
			}
		}
		value["content"] = content
	case "toolCallStart":
		value["type"] = "toolcall_start"
	case "toolCallDelta":
		value["type"] = "toolcall_delta"
		value["delta"] = event.Delta
	case "toolCallEnd":
		if event.ToolCall == nil {
			return nil, false
		}
		toolCall := map[string]any{"type": "toolCall", "id": event.ToolCall.ID, "name": event.ToolCall.Name, "arguments": json.RawMessage(event.ToolCall.Arguments)}
		if event.ToolCall.ThoughtSignature != nil {
			toolCall["thoughtSignature"] = *event.ToolCall.ThoughtSignature
		}
		value["type"] = "toolcall_end"
		value["toolCall"] = toolCall
	default:
		return nil, false
	}
	return value, true
}

func agentEventJSON(event agent.AgentEvent) (string, bool) {
	var value map[string]any
	switch event.Kind {
	case "agentStart":
		value = map[string]any{"type": "agent_start"}
	case "agentEnd":
		messages := event.Messages
		if messages == nil {
			messages = []agent.AgentMessage{}
		}
		value = map[string]any{"type": "agent_end", "messages": messages}
		if event.Aborted {
			value["aborted"] = true
		}
	case "turnStart":
		value = map[string]any{"type": "turn_start"}
	case "turnEnd":
		if event.Message == nil {
			return "", false
		}
		results := event.ToolResults
		if results == nil {
			results = []agent.ToolResultMessage{}
		}
		value = map[string]any{"type": "turn_end", "message": event.Message, "toolResults": results}
	case "messageStart":
		if event.Message == nil {
			return "", false
		}
		value = map[string]any{"type": "message_start", "message": event.Message}
	case "messageUpdate":
		delta, ok := slimAssistantMessageEvent(event.AssistantEvent)
		if !ok || event.Message == nil {
			return "", false
		}
		value = map[string]any{"type": "message_update", "message": event.Message, "assistantMessageEvent": delta}
	case "messageEnd":
		if event.Message == nil {
			return "", false
		}
		value = map[string]any{"type": "message_end", "message": event.Message}
	case "toolExecutionStart":
		value = map[string]any{"type": "tool_execution_start", "toolCallId": event.ToolCallID, "toolName": event.ToolName, "args": event.Args}
	case "toolExecutionProgress":
		value = map[string]any{"type": "tool_execution_progress", "toolCallId": event.ToolCallID, "toolName": event.ToolName, "elapsedMs": event.ElapsedMS}
	case "toolExecutionUpdate":
		value = map[string]any{"type": "tool_execution_update", "toolCallId": event.ToolCallID, "toolName": event.ToolName, "args": event.Args, "partialResult": event.PartialResult}
	case "toolExecutionEnd":
		value = map[string]any{"type": "tool_execution_end", "toolCallId": event.ToolCallID, "toolName": event.ToolName, "result": event.Result, "isError": event.IsError}
	default:
		return "", false
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", false
	}
	return strings.TrimSuffix(encoded.String(), "\n"), true
}

func runPromptsAndEmit(ctx context.Context, engine *core.SessionEngine, model types.Model, apiKey *string, options *RunOptions, root *InlineSessionNode) (int, error) {
	jsonMode := options.AppMode == AppModeJson
	boundary := newTurnBoundary(jsonMode)
	var subscription *agent.Subscription
	if jsonMode {
		if header, ok := sessionHeaderJSON(engine); ok {
			fmt.Println(header)
		}
		subscription = engine.Session.Agent.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
			if row, ok := agentEventJSON(event); ok {
				fmt.Println(row)
			}
			return nil
		})
		defer subscription.Unsubscribe()
	}
	goal := NewPrintGoalSurface(jsonMode, boundary.emitJSON)
	goal.SeedPublishBaseline(engine)
	goalAccounting := goal.WireAccounting(engine, engine.Session.Agent)
	defer goalAccounting.Unsubscribe()
	autonomous := NewHeadlessAutonomous(options.Config.Autonomous, options.Config.Cwd)
	accounting := autonomous.WireAccounting(engine.Session.Agent)
	defer accounting.Unsubscribe()
	WirePrintAutonomousContinuation(engine.Session.Agent, autonomous, func(ctx context.Context, turn agent.ShouldStopAfterTurnContext, unsettled bool) (GoalContinuationDecision, error) {
		return goal.NaturalContinuation(ctx, engine, model, unsettled)
	}, func(context.Context) bool {
		return hasUnsettledRLMWork(root)
	})
	prompts := make([]struct {
		text   string
		images []core.ImageContent
	}, 0, len(options.Messages)+1)
	if options.InitialMessage != nil {
		images := make([]core.ImageContent, 0, len(options.InitialImages))
		for _, raw := range options.InitialImages {
			image, ok := raw.(ImageContent)
			if !ok {
				return 1, fmt.Errorf("invalid initial image attachment")
			}
			images = append(images, core.ImageContent{Data: image.Data, MimeType: image.MimeType})
		}
		prompts = append(prompts, struct {
			text   string
			images []core.ImageContent
		}{*options.InitialMessage, images})
	}
	for _, text := range options.Messages {
		prompts = append(prompts, struct {
			text   string
			images []core.ImageContent
		}{text, nil})
	}
	autonomousMu, autonomousState := autonomous.StateHandle()
	var runErr error
	commandFailed := false
	for _, prompt := range prompts {
		if command := engine.Session.ClassifySessionCommand(prompt.text); command != nil {
			autonomousMu.Lock()
			execution := executePromptSessionCommand(ctx, engine, goal, model, apiKey, autonomousState, boundary, *command, prompt.images)
			autonomousMu.Unlock()
			if execution.Error != nil {
				fmt.Fprintln(os.Stderr, *execution.Error)
				commandFailed = true
				break
			}
			if execution.ContinuationMessage != nil {
				if err := goal.runSessionCommandContinuation(ctx, engine, boundary, model, apiKey, execution.ContinuationMessage); err != nil {
					runErr = err
					break
				}
			}
			if _, err := goal.DriveBoundary(ctx, engine, boundary, model, apiKey); err != nil {
				runErr = err
				break
			}
			continue
		}
		if err := boundary.runPreTurn(ctx, engine, model, apiKey); err != nil {
			runErr = err
			break
		}
		if _, err := engine.Session.PromptWithImages(ctx, prompt.text, prompt.images, core.PromptOptions{}); err != nil {
			runErr = err
			break
		}
		if err := engine.Session.Agent.WaitForIdle(ctx); err != nil {
			runErr = err
			break
		}
		if err := boundary.runAtSettledTurn(ctx, engine, model, apiKey); err != nil {
			runErr = err
			break
		}
		if _, err := goal.DriveBoundary(ctx, engine, boundary, model, apiKey); err != nil {
			runErr = err
			break
		}
		if !engine.GoalOwnsContinuationWakeup() {
			if _, err := autonomous.DriveBoundary(ctx, engine, boundary, model, apiKey); err != nil {
				runErr = err
				break
			}
		}
	}
	if runErr == nil && !commandFailed {
		for {
			drained, err := driveToQuiescence(ctx, root, engine, boundary, model, apiKey)
			if err != nil {
				runErr = err
				break
			}
			if drained {
				continue
			}
			decision := engine.ConsultGoalContinuation(core.ContinuationTriggerOwedRetry, core.GoalContinuationBlockers{})
			if decision.Err != nil {
				runErr = decision.Err
				break
			}
			switch decision.Kind {
			case "minted":
				goal.publishGoal(engine, false)
				if decision.Message == nil {
					runErr = fmt.Errorf("goal continuation minted without a message")
					break
				}
				if err := goal.runQueuedTurn(ctx, engine, boundary, model, apiKey, decision.Message); err != nil {
					runErr = err
					break
				}
			case "not_minted":
				goal.publishGoal(engine, false)
			case "not_owned", "nothing_owed", "owed":
			}
			if runErr != nil {
				break
			}
			if decision.Kind == "minted" {
				continue
			}
			ran, err := autonomous.DeliverRLMContinuation(ctx, engine, boundary, model, apiKey)
			if err != nil {
				runErr = err
				break
			}
			if ran {
				continue
			}
			boundaryRan, err := goal.DriveBoundary(ctx, engine, boundary, model, apiKey)
			if err != nil {
				runErr = err
				break
			}
			if !engine.GoalOwnsContinuationWakeup() {
				ran, err = autonomous.DriveBoundary(ctx, engine, boundary, model, apiKey)
				if err != nil {
					runErr = err
					break
				}
				boundaryRan = boundaryRan || ran
			}
			if boundaryRan {
				continue
			}
			break
		}
	}
	if commandFailed {
		boundary.dispose(ctx, engine, model, apiKey)
		return 1, nil
	}
	if runErr != nil {
		boundary.dispose(ctx, engine, model, apiKey)
		return 1, runErr
	}
	exitCode := 0
	if !jsonMode {
		state := engine.Session.Agent.State()
		result := core.SelectHeadlessTerminalResult(state.Messages)
		if result.Primary != nil {
			if stderr := result.Primary.StderrText(&exitCode); stderr != nil {
				fmt.Fprintln(os.Stderr, *stderr)
			}
			if exitCode == 0 {
				if text := result.Primary.StdoutText(); text != nil {
					fmt.Println(*text)
				}
			}
		}
		for _, outcome := range result.CompactionOutcomes {
			fmt.Fprintln(os.Stderr, outcome.Content)
			if outcome.Outcome == "failed" {
				exitCode = 1
			}
		}
	}
	if message := autonomous.ExitStderr(); message != "" {
		fmt.Fprintln(os.Stderr, message)
		exitCode = 1
	}
	boundary.dispose(ctx, engine, model, apiKey)
	if boundary.refineCommandFailedValue() {
		exitCode = 1
	}
	return exitCode, nil
}
func (b *TurnBoundary) AdmitContinuation(ctx context.Context, engine AutonomousContinuationEngine, model types.Model, apiKey *string, prompt string) error {
	concrete, ok := engine.(*core.SessionEngine)
	if !ok {
		return fmt.Errorf("unsupported autonomous continuation engine")
	}
	return b.admitContinuation(ctx, concrete, model, apiKey, prompt)
}
