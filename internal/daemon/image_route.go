package daemon

import "sync"

// ImageRouteDecisionFn resolves whether an image-bearing batch can use a
// configured image model. A nil model means no route is needed; errors refuse.
type ImageRouteDecisionFn func(hasImages bool, thinking string) (model any, err error)

// ImageRouteTargetFn installs a routed model, or restores the session target
// when passed nil.
type ImageRouteTargetFn func(model any)

// ImageRoute holds one episode's resolved model and the serving target that
// was replaced by it. The model remains opaque until daemon provider types land.
type ImageRoute struct {
	Model         any
	SessionTarget any
	Captured      bool
}

// ImageRouteState serializes route publication, installation, and restoration.
// Callbacks run under the lock and must not call back into this state.
type ImageRouteState struct {
	mu     sync.Mutex
	route  *ImageRoute
	decide ImageRouteDecisionFn
	swap   ImageRouteTargetFn
}

// NewImageRouteState creates routing state for one agent session.
func NewImageRouteState(decide ImageRouteDecisionFn, swap ImageRouteTargetFn) *ImageRouteState {
	return &ImageRouteState{decide: decide, swap: swap}
}

// Arm resolves and publishes the image route; batches without images clear it.
func (s *ImageRouteState) Arm(hasImages bool, thinking string) error {
	model, err := s.decide(hasImages, thinking)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if model == nil {
		s.route = nil
		return nil
	}
	s.route = &ImageRoute{Model: model}
	return nil
}

// Apply installs the route and captures the original target exactly once.
func (s *ImageRouteState) Apply(sessionTarget any) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.route == nil {
		return false
	}
	if !s.route.Captured {
		s.route.SessionTarget = sessionTarget
		s.route.Captured = true
	}
	s.swap(s.route.Model)
	return true
}

// Install reinstalls the currently armed model, for a failover/rebuild path.
func (s *ImageRouteState) Install() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.route == nil {
		return false
	}
	s.swap(s.route.Model)
	return true
}

// Clear disarms the route and restores the freshly resolved session target;
// capturedTarget is used only if the current target cannot be resolved.
func (s *ImageRouteState) Clear(currentTarget any, currentTargetErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	route := s.route
	s.route = nil
	if currentTargetErr == nil {
		s.swap(currentTarget)
		return
	}
	if route != nil && route.Captured {
		s.swap(route.SessionTarget)
	}
}

// Armed returns a detached snapshot of the current route.
func (s *ImageRouteState) Armed() *ImageRoute {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.route == nil {
		return nil
	}
	copy := *s.route
	return &copy
}
