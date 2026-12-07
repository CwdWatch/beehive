package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// WorkerOwnership records the client that created a session worker.
type WorkerOwnership struct {
	ClientID              string `json:"ownerClientId,omitempty"`
	Promoted              bool   `json:"promoted"`
	PromotedOwnerClientID string `json:"promotedOwnerClientId,omitempty"`
}

// Owns reports whether the client may operate on this owned worker.
func (o WorkerOwnership) Owns(clientID string) bool {
	return clientID != "" && !o.Promoted && o.ClientID == clientID
}

// PromoteBy clears ownership and records the client allowed to repeat promotion.
// Repeated promotion is idempotent only for that same client.
func (o *WorkerOwnership) PromoteBy(clientID string) bool {
	if clientID == "" {
		return false
	}
	if o.ClientID == clientID && !o.Promoted {
		o.ClientID = ""
		o.Promoted = true
		o.PromotedOwnerClientID = clientID
		return true
	}
	return o.Promoted && o.ClientID == "" && o.PromotedOwnerClientID == clientID
}

// Promote clears the owner so the session continues after its creating client disconnects.
func (o *WorkerOwnership) Promote() {
	o.ClientID = ""
	o.Promoted = true
	o.PromotedOwnerClientID = ""
}

// WorkerIdentity identifies the root session selectors accepted by supervisor operations.
type WorkerIdentity struct {
	RootActiveSessionID string
	RootSessionID       string
	Quarantined         bool
}

// MatchesWorkerSelector mirrors direct root-session matching and excludes quarantined identities.
func MatchesWorkerSelector(identity WorkerIdentity, selector string) bool {
	if identity.Quarantined || selector == "" {
		return false
	}
	return identity.RootActiveSessionID == selector || (identity.RootSessionID != "" && identity.RootSessionID == selector)
}

func (s *Supervisor) resolveLiveRetryTarget(selector string) (*ResidentWorker, error) {
	for _, worker := range s.registry.List() {
		if worker.IsIdentityQuarantined() {
			continue
		}
		worker.mu.Lock()
		matches := worker.Descriptor.RootActiveSessionID == selector || worker.Descriptor.RootSessionID != nil && *worker.Descriptor.RootSessionID == selector
		worker.mu.Unlock()
		if matches {
			return worker, nil
		}
	}
	worker, err := s.registry.Resolve(selector)
	if err != nil {
		return nil, fmt.Errorf("Unknown active session: %s", selector)
	}
	return worker, nil
}

func (s *Supervisor) liveRetrySummary(ctx context.Context, worker *ResidentWorker) any {
	reply, err := s.RouteCommandReady(ctx, worker, "get_state", json.RawMessage(`{}`), 30*time.Second, SupervisorInternal)
	if err != nil {
		return nil
	}
	response, err := reply.TypedResponse()
	if err != nil || !response.Success {
		return nil
	}
	return response.Data
}

func (s *Supervisor) completeLiveOwnedSession(req clientCommandContext) ClientDispatchResult {
	selector, ok := liveSelector(req.command.Payload)
	if !ok {
		return liveSessionFailure(req, "complete_owned_session requires activeSessionId")
	}
	worker, err := s.resolveLiveRetryTarget(selector)
	if err != nil {
		return liveSessionFailure(req, err.Error())
	}
	worker.mu.Lock()
	owner := worker.Descriptor.OwnerClientID
	owns := owner != nil && *owner == req.clientID
	worker.mu.Unlock()
	if !owns {
		return liveSessionFailure(req, "Session is not owned by this client")
	}
	if err := s.stopWorker(req.ctx, worker); err != nil {
		return liveSessionFailure(req, "Failed to persist the session stop: "+err.Error())
	}
	return liveSessionSuccess(req, nil)
}

func (s *Supervisor) promoteLiveOwnedSession(req clientCommandContext) ClientDispatchResult {
	selector, ok := liveSelector(req.command.Payload)
	if !ok {
		return liveSessionFailure(req, "promote_owned_session requires activeSessionId")
	}
	worker, err := s.resolveLiveRetryTarget(selector)
	if err != nil {
		return liveSessionFailure(req, err.Error())
	}
	worker.mu.Lock()
	owner := worker.Descriptor.OwnerClientID
	if owner != nil && *owner == req.clientID {
		if worker.Descriptor.Rest == nil {
			worker.Descriptor.Rest = make(map[string]json.RawMessage)
		}
		marker, _ := json.Marshal(*owner)
		worker.Descriptor.OwnerClientID = nil
		worker.Descriptor.Rest["promotedOwnerClientId"] = marker
		if err := PersistWorker(worker.DescriptorPath, worker.Descriptor); err != nil {
			worker.mu.Unlock()
			return liveSessionFailure(req, err.Error())
		}
		worker.mu.Unlock()
		worker.ClearLaunchEnv()
		return liveSessionSuccess(req, s.liveRetrySummary(req.ctx, worker))
	}
	var promotedOwner string
	_ = json.Unmarshal(worker.Descriptor.Rest["promotedOwnerClientId"], &promotedOwner)
	promoted := owner == nil && promotedOwner == req.clientID
	worker.mu.Unlock()
	if !promoted {
		return liveSessionFailure(req, "Session is not owned by this client")
	}
	return liveSessionSuccess(req, s.liveRetrySummary(req.ctx, worker))
}

func (s *Supervisor) retryLiveWorker(req clientCommandContext) ClientDispatchResult {
	selector, ok := liveSelector(req.command.Payload)
	if !ok {
		return liveSessionFailure(req, "retry_worker requires activeSessionId")
	}
	worker, err := s.resolveLiveRetryTarget(selector)
	if err != nil {
		return liveSessionFailure(req, err.Error())
	}
	worker.mu.Lock()
	if owner := worker.Descriptor.OwnerClientID; owner != nil && *owner != req.clientID {
		worker.mu.Unlock()
		return liveSessionFailure(req, "Unknown active session: "+selector)
	}
	worker.mu.Unlock()
	if s.isStopping(worker) {
		return liveSessionFailure(req, "Session worker is stopping; retry after it finishes")
	}
	worker.mu.Lock()
	worker.consecutiveFailures = 0
	worker.Descriptor.ConsecutiveFailures = 0
	worker.Descriptor.StopRequestedAt, worker.Descriptor.ArchiveOnStop = nil, nil
	worker.Descriptor.Lifecycle = "recovering"
	lastError := worker.Descriptor.LastError
	connected := worker.route.Connected
	if err := PersistWorker(worker.DescriptorPath, worker.Descriptor); err != nil {
		worker.mu.Unlock()
		return liveSessionFailure(req, err.Error())
	}
	var epoch uint64
	if !connected {
		epoch = worker.monitorGeneration.Claim()
	}
	worker.mu.Unlock()
	if !connected {
		s.CloseChildrenOfDeadParent(req.ctx, worker)
		if err := s.RelaunchSupervised(req.ctx, worker, epoch); err != nil {
			if lastError != nil {
				return liveSessionFailure(req, *lastError)
			}
			return liveSessionFailure(req, err.Error())
		}
	}
	worker.mu.Lock()
	if !connected && !worker.monitorGeneration.IsCurrent(epoch) {
		worker.mu.Unlock()
		return liveSessionFailure(req, "Session worker retry was superseded")
	}
	worker.Descriptor.Lifecycle = "ready"
	_ = PersistWorker(worker.DescriptorPath, worker.Descriptor)
	worker.mu.Unlock()
	return liveSessionSuccess(req, s.liveRetrySummary(req.ctx, worker))
}
