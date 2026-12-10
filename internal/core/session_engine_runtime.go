package core

import (
	"bytes"
	"encoding/json"
	"sync"

	"github.com/csmoke66/beehive/internal/types"
)

// QueuedGoalContextPurge removes a continuation queued behind a goal completion.
type QueuedGoalContextPurge func() error

// CronMutationHook notifies the scheduler after a heartbeat mutation.
type CronMutationHook func(RlmHeartbeatMutation) error

// SessionRuntime binds goal and scheduler host requests to one persisted session.
type SessionRuntime struct {
	mu                sync.Mutex
	goalDriver        *GoalDriver
	cronStore         *AgentCronJobStore
	activeSessionID   string
	binding           SessionBinding
	goalCompletePurge QueuedGoalContextPurge
	cronMutationHook  CronMutationHook
}

// NewSessionRuntime rehydrates goal state and binds optional heartbeat scheduling.
func NewSessionRuntime(session *SessionManager, cronStore *AgentCronJobStore, activeSessionID string, binding SessionBinding) *SessionRuntime {
	return &SessionRuntime{goalDriver: LoadPersistedGoalDriver(session), cronStore: cronStore, activeSessionID: activeSessionID, binding: binding}
}

func (r *SessionRuntime) SetGoalCompletePurge(purge QueuedGoalContextPurge) {
	r.mu.Lock()
	r.goalCompletePurge = purge
	r.mu.Unlock()
}

func (r *SessionRuntime) SetCronMutationHook(hook CronMutationHook) {
	r.mu.Lock()
	r.cronMutationHook = hook
	r.mu.Unlock()
}

func (r *SessionRuntime) GoalDriver() *GoalDriver { return r.goalDriver }

func (r *SessionRuntime) CronStore() *AgentCronJobStore { return r.cronStore }

func decodeRuntimePayload(raw json.RawMessage) (map[string]any, error) {
	var data map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	err := decoder.Decode(&data)
	return data, err
}

// RegisterHostHandlers installs goal handlers and heartbeat handlers when a scheduler is wired.
func (r *SessionRuntime) RegisterHostHandlers(session *SessionManager, handlers *HostRequestHandlers) {
	r.mu.Lock()
	goalDriver := r.goalDriver
	goalCompletePurge := r.goalCompletePurge
	cronStore := r.cronStore
	activeSessionID := r.activeSessionID
	binding := r.binding
	cronMutationHook := r.cronMutationHook
	r.mu.Unlock()

	for _, requestType := range []string{"goal.get", "goal.create", "goal.complete"} {
		requestType := requestType
		handlers.Register(requestType, func(payload HostRequestPayload) (json.RawMessage, error) {
			data, err := decodeRuntimePayload(payload.Data)
			if err != nil {
				return nil, err
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if requestType == "goal.complete" && goalCompletePurge != nil {
				state := goalDriver.State()
				if state.Objective != nil && state.Status != types.GoalStatusIdle {
					if err := goalCompletePurge(); err != nil {
						return nil, err
					}
				}
			}
			response, err := HandleGoalHostRequest(requestType, data, goalDriver, session)
			if err != nil {
				return nil, err
			}
			return json.Marshal(response)
		})
	}
	if cronStore == nil {
		return
	}
	for _, requestType := range []string{"rlm_heartbeat.list", "rlm_heartbeat.create", "rlm_heartbeat.update", "rlm_heartbeat.delete"} {
		requestType := requestType
		handlers.Register(requestType, func(payload HostRequestPayload) (json.RawMessage, error) {
			data, err := decodeRuntimePayload(payload.Data)
			if err != nil {
				return nil, err
			}
			actualType := "rlm_heartbeat.list"
			if value, ok := data["type"].(string); ok {
				actualType = value
			}
			outcome, err := handleRlmHeartbeatHostRequest(actualType, data, cronStore, activeSessionID, binding, cronMutationHook)
			if err != nil {
				return nil, err
			}
			if outcome.Mutation != nil && cronMutationHook != nil {
				outcome.Mutation.DropQueued = false
				if err := cronMutationHook(*outcome.Mutation); err != nil {
					return nil, err
				}
			}
			return json.Marshal(outcome.Response)
		})
	}
}
