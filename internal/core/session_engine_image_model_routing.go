package core

// ImageRouteDecision is the routing decision for one dispatched batch. A nil
// model means the batch stays on the session model; an error refuses the turn.
type ImageRouteDecision func(hasImages bool, thinking string) (model any, err error)

// ImageRouteTargetSwap replaces the serving target, or restores the session target.
type ImageRouteTargetSwap func(model any)

// ImageModelRouter is the host seam used by turn dispatch for image routing.
type ImageModelRouter struct {
	Decide     ImageRouteDecision
	SwapTarget ImageRouteTargetSwap
}
