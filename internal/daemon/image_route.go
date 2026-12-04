package daemon

import (
	"errors"
	"fmt"
	"sync"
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

// ImageRouteHooks bind image routing to the session's model/auth resolver and
// provider target slots. Resolve must return nil for non-routing batches and
// an actionable error for unusable image-model settings.
type ImageRouteHooks struct {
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
	if hooks.Resolve == nil || hooks.Allowlist == nil || hooks.CurrentTarget == nil || hooks.SetTarget == nil {
		return nil, errors.New("image route requires resolver, allowlist, and target hooks")
	}
	return &ImageRouteState{hooks: hooks}, nil
}

// Arm resolves and publishes the route, clearing prior routing when the batch
// has no images or the resolver reports that routing is unnecessary.
func (s *ImageRouteState) Arm(carriesImages bool) error {
	s.reload.Lock()
	defer s.reload.Unlock()
	route, err := s.hooks.Resolve(carriesImages)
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
	if !allowlist.AllowsModel(route.Provider, route.ModelID) {
		if s.hooks.NoteRefused != nil {
			s.hooks.NoteRefused("image_route", selector)
		}
		return fmt.Errorf("model %q is not allowed", selector)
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
