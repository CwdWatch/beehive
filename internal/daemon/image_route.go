package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// ImageRouteValue is the resolved image-model serving decision. Target and
// AgentOverride are intentionally opaque here: the owning core/agent packages
// provide their concrete values when wiring the router.
type ImageRouteValue struct {
	Provider      string
	ModelID       string
	Target        any
	AgentOverride any
}

// ImageRoute is the routed target for one dispatched episode. SessionTarget
// captures the target replaced by the first routed attempt for restore fallback.
type ImageRoute struct {
	Value         ImageRouteValue
	SessionTarget any
}

// ImageModelRoutingInputs contains the model, settings, catalog, and auth
// evidence needed to make an image-route decision.
type ImageModelRoutingInputs struct {
	SessionModel        *types.Model
	ThinkingLevel       types.ModelThinkingLevel
	ServiceTier         *types.ServiceTier
	ImageModelReference *string
	AvailableModels     []*types.Model
	HasConfiguredAuth   func(*types.Model) bool
	BlockImages         bool
}

// ResolvedImageModel is the image-capable model with session request options
// clamped to capabilities supported by that model.
type ResolvedImageModel struct {
	Model         *types.Model
	ThinkingLevel types.ModelThinkingLevel
	ServiceTier   *types.ServiceTier
}

// ResolveImageModelOverride selects the authenticated image model for a
// text-only session model. Missing, ambiguous, unauthenticated, or
// non-image-capable references are refused rather than silently downgraded.
func ResolveImageModelOverride(inputs ImageModelRoutingInputs) (*ResolvedImageModel, error) {
	if inputs.SessionModel == nil {
		return nil, errors.New("session model is unavailable")
	}
	if ai.SupportsImageInput(inputs.SessionModel) || inputs.BlockImages {
		return nil, nil
	}
	if inputs.ImageModelReference == nil {
		return nil, fmt.Errorf("This turn attaches images, but the selected model (%s/%s) does not accept image input.\n\nPick one:\n- Switch the session model to an image-capable one in /settings > Models > Primary model, or\n- Set imageModel in settings.json to an image-capable model (\"provider/model-id\" or a bare id), e.g. \"anthropic/claude-sonnet-4-5\"\n\nThen resend the message. Without it the request would silently drop the images.", inputs.SessionModel.Provider, inputs.SessionModel.ID)
	}
	reference := strings.TrimSpace(*inputs.ImageModelReference)
	var model *types.Model
	if reference != "" {
		canonical := strings.ToLower(reference)
		matches := matchingImageModels(inputs.AvailableModels, func(m *types.Model) bool {
			return strings.ToLower(m.Provider+"/"+m.ID) == canonical
		})
		if len(matches) == 1 {
			model = matches[0]
		} else if len(matches) == 0 {
			if provider, id, ok := strings.Cut(reference, "/"); ok && strings.TrimSpace(provider) != "" && strings.TrimSpace(id) != "" {
				matches = matchingImageModels(inputs.AvailableModels, func(m *types.Model) bool {
					return strings.EqualFold(m.Provider, strings.TrimSpace(provider)) && strings.EqualFold(m.ID, strings.TrimSpace(id))
				})
				if len(matches) == 1 {
					model = matches[0]
				}
				if len(matches) > 1 {
					return nil, unusableImageModelError(reference)
				}
			}
			if model == nil {
				matches = matchingImageModels(inputs.AvailableModels, func(m *types.Model) bool { return strings.EqualFold(m.ID, reference) })
				if len(matches) == 1 {
					model = matches[0]
				}
			}
		}
	}
	if model == nil || !ai.SupportsImageInput(model) || inputs.HasConfiguredAuth == nil || !inputs.HasConfiguredAuth(model) {
		return nil, unusableImageModelError(*inputs.ImageModelReference)
	}
	requestedThinkingLevel := inputs.ThinkingLevel
	if requestedThinkingLevel == "" {
		requestedThinkingLevel = types.ThinkingLevelOff
	}
	thinking := types.ClampThinkingLevel(model, requestedThinkingLevel)
	var tier *types.ServiceTier
	if inputs.ServiceTier != nil {
		value := *inputs.ServiceTier
		if value == types.ServiceTierPriority && !types.SupportsFastMode(model) {
			value = types.ServiceTierDefault
		}
		tier = &value
	}
	return &ResolvedImageModel{Model: model, ThinkingLevel: thinking, ServiceTier: tier}, nil
}

func unusableImageModelError(reference string) error {
	return fmt.Errorf("imageModel %q could not be resolved to an available, image-capable, authenticated model.\n\nFix the imageModel setting (settings.json) or authenticate the provider, then resend the message.", reference)
}

func (e *AgentSessionEngine) resolveImageEpisodeRoute(model types.Model, thinking types.ModelThinkingLevel, tier *types.ServiceTier) (*core.ResolvedImageModel, error) {
	if ai.SupportsImageInput(&model) {
		return nil, nil
	}
	cwd := e.CWD()
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, e.config.AgentDir))
	if settings.GetBlockImages() {
		return nil, nil
	}
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	var available []*types.Model
	if registry != nil {
		models := registry.GetAvailable()
		for i := range models {
			available = append(available, &models[i])
		}
	}
	route, err := ResolveImageModelOverride(ImageModelRoutingInputs{
		SessionModel: &model, ThinkingLevel: thinking, ServiceTier: tier,
		ImageModelReference: settings.GetImageModel(), AvailableModels: available,
		HasConfiguredAuth: func(candidate *types.Model) bool { return e.ResolveRequestAuth(*candidate).OK },
	})
	if err != nil || route == nil {
		return nil, err
	}
	selector := route.Model.Provider + "/" + route.Model.ID
	if err := AssertModelAllowed(LoadModelAllowlist(cwd, e.config.AgentDir), selector); err != nil {
		return nil, err
	}
	if err := AssertModelAllowed(e.modelSelectionPolicy(), selector); err != nil {
		return nil, err
	}
	return &core.ResolvedImageModel{Model: *route.Model, ThinkingLevel: route.ThinkingLevel, ServiceTier: route.ServiceTier}, nil
}

// CustomMessageCarriesImages reports whether a custom message attaches image
// blocks; textual custom messages do not trigger image-model routing.
func CustomMessageCarriesImages(message *types.CustomMessage) bool {
	if message == nil {
		return false
	}
	for _, block := range message.Content.Blocks {
		if block.Type == "image" {
			return true
		}
	}
	return false
}

func matchingImageModels(models []*types.Model, predicate func(*types.Model) bool) []*types.Model {
	matches := make([]*types.Model, 0, 1)
	for _, model := range models {
		if model != nil && predicate(model) {
			matches = append(matches, model)
		}
	}
	return matches
}

// ImageRouteHooks bind image routing to the session's model/auth resolver and
// provider target slots. Inputs supplies policy inputs; BuildRoute constructs
// provider/agent values from the policy result. Resolve is an optional adapter
// for hosts that already provide the combined operation.
type ImageRouteHooks struct {
	Inputs               func() (ImageModelRoutingInputs, error)
	BuildRoute           func(*ResolvedImageModel) (*ImageRouteValue, error)
	Resolve              func(carriesImages bool) (*ImageRouteValue, error)
	Allowlist            func() (DaemonAllowlist, error)
	NoteRefused          func(surface, selector string)
	CurrentTarget        func() any
	SetTarget            func(any)
	SetAgentOverride     func(any)
	ClearAgentOverride   func()
	ResolveSessionTarget func() (any, error)
}

// ImageRouteState serializes arm/apply/restore operations. The hooks are
// expected to be wired to the same session engine whose turns use this state.
type ImageRouteState struct {
	reload sync.Mutex
	mu     sync.Mutex
	route  *ImageRoute
	hooks  ImageRouteHooks
}

// NewImageRouteState creates a route state machine backed by the session hooks.
func NewImageRouteState(hooks ImageRouteHooks) (*ImageRouteState, error) {
	if (hooks.Resolve == nil && (hooks.Inputs == nil || hooks.BuildRoute == nil)) || hooks.Allowlist == nil || hooks.CurrentTarget == nil || hooks.SetTarget == nil {
		return nil, errors.New("image route requires policy/build or resolve hooks, allowlist, and target hooks")
	}
	return &ImageRouteState{hooks: hooks}, nil
}

func (s *ImageRouteState) resolve(carriesImages bool) (*ImageRouteValue, error) {
	if s.hooks.Resolve != nil {
		return s.hooks.Resolve(carriesImages)
	}
	if !carriesImages {
		return nil, nil
	}
	inputs, err := s.hooks.Inputs()
	if err != nil {
		return nil, err
	}
	resolved, err := ResolveImageModelOverride(inputs)
	if err != nil || resolved == nil {
		return nil, err
	}
	route, err := s.hooks.BuildRoute(resolved)
	if err != nil {
		return nil, err
	}
	if route == nil {
		return nil, errors.New("image route builder returned no route")
	}
	if route.Provider == "" {
		route.Provider = resolved.Model.Provider
	}
	if route.ModelID == "" {
		route.ModelID = resolved.Model.ID
	}
	return route, nil
}

// Arm resolves and publishes the route, clearing prior routing when the batch
// has no images or the resolver reports that routing is unnecessary.
func (s *ImageRouteState) Arm(carriesImages bool) error {
	s.reload.Lock()
	defer s.reload.Unlock()
	route, err := s.resolve(carriesImages)
	if err != nil {
		return err
	}
	if route == nil {
		s.mu.Lock()
		s.route = nil
		s.mu.Unlock()
		return nil
	}
	selector := route.Provider + "/" + route.ModelID
	allowlist, err := s.hooks.Allowlist()
	if err != nil {
		return fmt.Errorf("load model allowlist: %w", err)
	}
	if err := AssertModelAllowed(allowlist, selector); err != nil {
		if s.hooks.NoteRefused != nil {
			s.hooks.NoteRefused("image_route", selector)
		}
		return err
	}
	s.mu.Lock()
	s.route = &ImageRoute{Value: *route}
	s.mu.Unlock()
	return nil
}

// Apply swaps the serving target and agent override to the armed image model.
// The first swap captures the session target, and capture/install is atomic
// with respect to clearing and reloads.
func (s *ImageRouteState) Apply() bool {
	s.reload.Lock()
	defer s.reload.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.route == nil {
		return false
	}
	if s.route.SessionTarget == nil {
		s.route.SessionTarget = s.hooks.CurrentTarget()
	}
	s.hooks.SetTarget(s.route.Value.Target)
	if s.hooks.SetAgentOverride != nil {
		s.hooks.SetAgentOverride(s.route.Value.AgentOverride)
	}
	return true
}

// InstallArmedTarget installs the armed target, such as during failover.
func (s *ImageRouteState) InstallArmedTarget() bool {
	s.reload.Lock()
	defer s.reload.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.route == nil {
		return false
	}
	s.hooks.SetTarget(s.route.Value.Target)
	return true
}

// Clear removes routing and restores the freshly resolved session target. The
// captured target is used only when fresh resolution fails.
func (s *ImageRouteState) Clear() {
	s.reload.Lock()
	defer s.reload.Unlock()
	s.mu.Lock()
	route := s.route
	s.route = nil
	s.mu.Unlock()
	if route == nil {
		return
	}
	if s.hooks.ClearAgentOverride != nil {
		s.hooks.ClearAgentOverride()
	}
	if s.hooks.ResolveSessionTarget != nil {
		if target, err := s.hooks.ResolveSessionTarget(); err == nil {
			s.hooks.SetTarget(target)
			return
		}
	}
	if route.SessionTarget != nil {
		s.hooks.SetTarget(route.SessionTarget)
	}
}

// Armed returns a copy of the current route, if any.
func (s *ImageRouteState) Armed() *ImageRoute {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.route == nil {
		return nil
	}
	copy := *s.route
	return &copy
}

// rawCarriesImage reports whether any queued attachment is an image; audio and file attachments never trigger image-model routing.
func rawCarriesImage(raws []json.RawMessage) bool {
	for _, raw := range raws {
		var image agent.ImageContent
		if json.Unmarshal(raw, &image) != nil || image.IsImage() {
			return true
		}
	}
	return false
}
