package daemon

import (
	"context"
	"fmt"
	"os"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const PluginProvider = "plugin"

type PluginRouteFacts struct {
	EstimatedInputTokens uint64
	HasImages            bool
	ThinkingLevel        string
	ServiceTier          string
}
type RoutedModel struct {
	Provider      string
	ID            string
	ContextWindow uint64
	MaxTokens     uint64
}
type PluginRouteResolver func(router RoutedModel, available []RoutedModel, facts PluginRouteFacts) (RoutedModel, error)

// ResolvePluginTurnRoute asks the plugin router for one target and never falls back on failure.
func ResolvePluginTurnRoute(router RoutedModel, catalog []RoutedModel, policy DaemonAllowlist, facts PluginRouteFacts, resolve PluginRouteResolver) (RoutedModel, error) {
	if router.Provider != PluginProvider {
		return router, nil
	}
	available := make([]RoutedModel, 0, len(catalog))
	for _, model := range catalog {
		if model.Provider != PluginProvider && policy.AllowsModel(model.Provider, model.ID) {
			available = append(available, model)
		}
	}
	if resolve == nil {
		return RoutedModel{}, fmt.Errorf("plugin route resolver unavailable")
	}
	target, err := resolve(router, available, facts)
	if err != nil {
		return RoutedModel{}, err
	}
	if target.Provider == PluginProvider {
		return RoutedModel{}, fmt.Errorf("plugin router cannot route to another plugin")
	}
	if !policy.AllowsModel(target.Provider, target.ID) {
		return RoutedModel{}, fmt.Errorf("plugin route target %s/%s is disallowed", target.Provider, target.ID)
	}
	var selected *RoutedModel
	for i := range available {
		if available[i].Provider == target.Provider && available[i].ID == target.ID {
			selected = &available[i]
			break
		}
	}
	if selected == nil {
		return RoutedModel{}, fmt.Errorf("plugin route target %s/%s is not available", target.Provider, target.ID)
	}
	if router.ContextWindow > 0 && (selected.ContextWindow == 0 || router.ContextWindow < selected.ContextWindow) {
		selected.ContextWindow = router.ContextWindow
	}
	if router.MaxTokens > 0 && (selected.MaxTokens == 0 || router.MaxTokens < selected.MaxTokens) {
		selected.MaxTokens = router.MaxTokens
	}
	return *selected, nil
}

func (e *AgentSessionEngine) pluginHostInstance() (*core.PluginHost, error) {
	e.pluginHostMu.Lock()
	defer e.pluginHostMu.Unlock()
	if e.closed.Load() {
		return nil, os.ErrClosed
	}
	if e.pluginHost == nil {
		cwd := e.config.CWD
		e.pluginHost = core.NewPluginHost(&cwd)
	}
	return e.pluginHost, nil
}

type pluginTurnRouteResolver func(context.Context, *BuiltHandles, types.Model, PromptRequest) (core.ResolvedImageModel, bool, error)

type promptEpisode struct {
	resolve   pluginTurnRouteResolver
	route     *core.ResolvedImageModel
	attempted bool
}

func (e *AgentSessionEngine) armPluginTurnRoute(ctx context.Context, handles *BuiltHandles, router types.Model, request PromptRequest) (core.ResolvedImageModel, bool, error) {
	if router.Provider != PluginProvider {
		return core.ResolvedImageModel{}, false, nil
	}
	resolved, err := e.routeWithPlugin(ctx, handles, router, request)
	if err != nil {
		e.notePluginRouter(nil)
		return core.ResolvedImageModel{}, true, err
	}
	e.notePluginRouter(&resolved.Model)
	e.SetPluginLastTarget(&resolved.Model)
	return *resolved, true, nil
}

func (e *AgentSessionEngine) routeWithPlugin(ctx context.Context, handles *BuiltHandles, router types.Model, request PromptRequest) (*core.ResolvedImageModel, error) {
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	if registry == nil {
		return nil, fmt.Errorf("model registry is not configured")
	}
	policy := e.modelSelectionPolicy()
	models := registry.GetAvailable()
	available := make([]*types.Model, 0, len(models))
	for i := range models {
		model := &models[i]
		if model.Provider != PluginProvider && policy.AllowsModel(model.Provider, model.ID) {
			available = append(available, model)
		}
	}
	var hasImages bool
	if len(request.Images) != 0 {
		hasImages = true
	}
	for _, row := range request.Batch {
		if len(row.Images) != 0 {
			hasImages = true
			break
		}
	}
	var messageTokens uint64
	if router.ContextWindow > 0 {
		messageTokens = core.EstimateContextTokens(handles.TurnAgent.State().Messages).Tokens
	}
	turn := core.RouteTurn{EstimatedInputTokens: messageTokens + uint64(len(request.Message))/4, HasImages: hasImages}
	activeID := ""
	if e.config.SupervisorLink != nil {
		activeID = e.config.SupervisorLink.ActiveSessionID
	}
	sessionID, sessionName := "", (*string)(nil)
	if handles.Session != nil && handles.Session.Session != nil && handles.Session.Session.Session != nil {
		session := handles.Session.Session.Session
		sessionID, sessionName = session.SessionID(), session.GetSessionName()
	}
	e.serviceTierMu.RLock()
	serviceTier := e.serviceTier
	if serviceTier != nil {
		value := *serviceTier
		serviceTier = &value
	}
	e.serviceTierMu.RUnlock()
	facts := core.RouteTurnFacts{
		Session:       core.RouteSession{ActiveID: activeID, SessionID: sessionID, CWD: e.config.CWD, Name: sessionName, Depth: e.rlmDepth.Load(), IsSubagent: e.rlmDepth.Load() > 0},
		Turn:          turn,
		ThinkingLevel: types.ModelThinkingLevel(e.EffectiveThinkingLevel()),
		ServiceTier:   serviceTier,
	}
	host, err := e.pluginHostInstance()
	if err != nil {
		return nil, err
	}
	return core.ResolvePluginRoute(ctx, host, core.NewPlanUsageSource(e.config.AgentDir), &router, available, facts)
}
