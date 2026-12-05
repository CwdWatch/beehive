package cli

import (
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
		code = RunInteractiveMode()
	case AppModeDaemon:
		code, err = RunDaemonMode(options.DaemonSocket)
	case AppModeRpc:
		code, err = runRPCMode(&options)
	case AppModeAcp:
		code, err = runAcpMode(&options)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", errorChainText(err))
		return 1, nil
	}
	return code, nil
}

func errorChainText(err error) string {
	var chain []string
	for err != nil {
		chain = append(chain, err.Error())
		err = errors.Unwrap(err)
	}
	return strings.Join(chain, ": ")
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
	if faux != nil {
		return buildFauxEngineWith(ctx, options, faux, manager, executionMode, embedding)
	}
	return buildHeadlessEngineWith(ctx, options, manager, executionMode, embedding)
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
		model, _, err = selectHeadlessModel(options, manager, registry, settings, allModels)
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
		imageRouter = headlessImageModelRouter(providerTarget, armedTarget, cwd, agentDir, model, registry, settings)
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
	telemetryEnabled := &core.RecordingSwitch{Enabled: func() bool { return !options.Config.TelemetryDisabled }}
	telemetry := &core.TelemetryWiring{ExecutionMode: &mode, TelemetryEnabled: telemetryEnabled}
	steering := core.QueueMode(settings.GetSteeringMode())
	followUp := core.QueueMode(settings.GetFollowUpMode())
	engine, err := core.CreateSession(ctx, &core.SessionEngineConfig{
		CWD: cwd, AgentDir: agentDir, Model: &agentModel, ThinkingLevel: &agentThinking,
		StreamFn: streamFn, CustomSystemPrompt: options.Config.SystemPrompt, PromptGuidelines: options.Config.AppendSystemPrompt,
		SessionManager: manager, ExtraHostHandlers: fields.ExtraHostHandlers, RlmSubagentHost: fields.RlmSubagentHost,
		RlmDepth: fields.RlmDepth, FactoryChild: fields.FactoryChild, Daemonless: true, ModelInfo: &model,
		Telemetry: telemetry, SteeringMode: &steering, FollowUpMode: &followUp, BashNoticeWake: bashWake,
		KernelReadyGate: fields.KernelReadyGate, OnLateSentAgentMessage: fields.OnLateSentAgentMessage,
		AdditionalSkillPaths: options.Config.Skills, AdditionalPromptPaths: options.Config.PromptTemplates,
		ImageModelRouter: imageRouter,
	})
	if err != nil {
		return nil, err
	}
	return &HeadlessEngine{Engine: engine, Model: model, APIKey: apiKey, ProviderTarget: providerTarget, RPCBashWake: fields.RPCBashWake}, nil
}

func selectHeadlessModel(options *RunOptions, manager *core.SessionManager, registry *core.ModelRegistry, settings *core.SettingsManager, allModels []types.Model) (types.Model, *types.ModelThinkingLevel, error) {
	var selected *types.Model
	var selectedThinking *types.ModelThinkingLevel
	explicit := options.Config.Provider != nil || options.Config.Model != nil
	if explicit {
		modelRef := ""
		if options.Config.Model != nil {
			modelRef = *options.Config.Model
		}
		resolved := core.ResolveCLIModel(options.Config.Provider, modelRef, allModels)
		if resolved.Error != nil {
			return types.Model{}, nil, fmt.Errorf("%s", *resolved.Error)
		}
		selected, selectedThinking = resolved.Model, resolved.ThinkingLevel
	}
	continuing := options.Session.ContinueRecent || options.Session.Resume != nil || options.Session.Fork != nil
	var contextModel *[2]string
	var contextThinking string
	if manager != nil {
		active := manager.ActiveContext()
		contextModel, contextThinking = active.Model, active.ThinkingLevel
	}
	if selected == nil && continuing && contextModel != nil {
		selected = core.FindSessionModel(registry, contextModel[0], contextModel[1])
		if selected != nil {
			level := types.ModelThinkingLevel(contextThinking)
			selectedThinking = &level
		}
	}
	var scoped []core.ScopedModel
	if options.Config.Models != nil {
		scoped = core.ResolveModelScopeFromModels(*options.Config.Models, allModels)
	}
	if selected == nil {
		selected = core.FindInitialModel(core.InitialModelOptions{
			ScopedModels: scoped, DefaultProvider: settings.GetDefaultProvider(), DefaultModelID: settings.GetDefaultModel(),
			IsContinuing: continuing, AllModels: allModels, AvailableModels: allModels,
		})
	}
	if selected == nil {
		return types.Model{}, nil, fmt.Errorf("no model is available; configure a provider or add models to models.json")
	}
	if selectedThinking == nil {
		for _, scopedModel := range scoped {
			if scopedModel.Model.Provider == selected.Provider && scopedModel.Model.ID == selected.ID {
				selectedThinking = scopedModel.ThinkingLevel
				break
			}
		}
	}
	return *selected, selectedThinking, nil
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

func headlessImageModelRouter(providerTarget, armedTarget *core.ProviderTargetSlot, cwd, agentDir string, initialModel types.Model, registry *core.ModelRegistry, settings *core.SettingsManager) *core.ImageModelRouter {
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
				policy := daemon.SessionModelOverride(settings.GetAllowedModels(), false)
				available := make([]*types.Model, 0, len(all))
				for i := range all {
					if all[i].Provider == core.PluginProvider || !policy.AllowsModel(all[i].Provider, all[i].ID) {
						continue
					}
					model := all[i]
					available = append(available, &model)
				}
				turn := core.RouteTurnFacts{Session: core.RouteSession{CWD: cwd}, Turn: core.RouteTurn{EstimatedInputTokens: 0, HasImages: hasImages}, ThinkingLevel: types.ModelThinkingLevel(thinking)}
				return core.ResolvePluginRoute(pluginHost, usage, &sessionModel, available, turn)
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
func runPromptsAndEmit(ctx context.Context, engine *core.SessionEngine, model types.Model, apiKey *string, options *RunOptions, root *InlineSessionNode) (int, error) {
	jsonMode := options.AppMode == AppModeJson
	boundary := newTurnBoundary(jsonMode)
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
	var subscription *agent.Subscription
	if jsonMode {
		subscription = engine.Session.Agent.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
			if event.Kind != "messageEnd" || event.Message == nil {
				return nil
			}
			row, err := json.Marshal(map[string]any{"type": "message", "message": event.Message})
			if err == nil {
				fmt.Println(string(row))
			}
			return nil
		})
		defer subscription.Unsubscribe()
	}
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
	var runErr error
	for _, prompt := range prompts {
		if engine.Session.ClassifySessionCommand(prompt.text) != nil {
			if _, err := engine.Session.PromptWithImages(prompt.text, prompt.images, core.PromptOptions{}); err != nil {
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
		if err := goal.DriveBoundary(ctx, engine, boundary, model, apiKey); err != nil {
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
	if runErr == nil {
		for {
			drained, err := driveToQuiescence(ctx, root, engine, boundary, model, apiKey)
			if err != nil {
				runErr = err
				break
			}
			if drained {
				continue
			}
			if err := goal.DriveBoundary(ctx, engine, boundary, model, apiKey); err != nil {
				runErr = err
				break
			}
			ran, err := autonomous.DeliverRLMContinuation(ctx, engine, boundary, model, apiKey)
			if err != nil {
				runErr = err
				break
			}
			if ran {
				continue
			}
			ran, err = autonomous.DriveBoundary(ctx, engine, boundary, model, apiKey)
			if err != nil {
				runErr = err
				break
			}
			if ran {
				continue
			}
			break
		}
	}
	boundary.dispose(ctx, engine, model, apiKey)
	if runErr != nil {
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
	return exitCode, nil
}
func (b *TurnBoundary) AdmitContinuation(ctx context.Context, engine AutonomousContinuationEngine, model types.Model, apiKey *string, prompt string) error {
	concrete, ok := engine.(*core.SessionEngine)
	if !ok {
		return fmt.Errorf("unsupported autonomous continuation engine")
	}
	return b.admitContinuation(ctx, concrete, model, apiKey, prompt)
}
