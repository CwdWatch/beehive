package core

import (
	"bytes"
	"encoding/json"
	"sync"
)

// QueuedGoalContextPurge removes a continuation queued behind a goal completion.
type QueuedGoalContextPurge func()

// CronMutationHook notifies the scheduler after a heartbeat mutation.
type CronMutationHook func(RlmHeartbeatMutation)

// SessionRuntime binds goal and scheduler host requests to one persisted session.
type SessionRuntime struct {
	mu                sync.Mutex
	GoalDriver        *GoalDriver
	CronStore         *AgentCronJobStore
	ActiveSessionID   string
	Binding           SessionBinding
	GoalCompletePurge QueuedGoalContextPurge
	CronMutationHook  CronMutationHook
}

// NewSessionRuntime rehydrates goal state and binds optional heartbeat scheduling.
func NewSessionRuntime(session *SessionManager, cronStore *AgentCronJobStore, activeSessionID string, binding SessionBinding) *SessionRuntime {
	return &SessionRuntime{GoalDriver: LoadPersistedGoalDriver(session), CronStore: cronStore, ActiveSessionID: activeSessionID, Binding: binding}
}

func (r *SessionRuntime) SetGoalCompletePurge(purge QueuedGoalContextPurge) {
	r.GoalCompletePurge = purge
}
func (r *SessionRuntime) SetCronMutationHook(hook CronMutationHook) { r.CronMutationHook = hook }

func decodeRuntimePayload(raw json.RawMessage) (map[string]any, error) {
	var data map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	err := decoder.Decode(&data)
	return data, err
}

// RegisterHostHandlers installs goal handlers and heartbeat handlers when a scheduler is wired.
func (r *SessionRuntime) RegisterHostHandlers(session *SessionManager, handlers *HostRequestHandlers) {
	for _, requestType := range []string{"goal.get", "goal.create", "goal.complete"} {
		requestType := requestType
		handlers.Register(requestType, func(payload HostRequestPayload) (json.RawMessage, error) {
			data, err := decodeRuntimePayload(payload.Data)
			if err != nil {
				return nil, err
			}
			r.mu.Lock()
			response, err := HandleGoalHostRequest(requestType, data, r.GoalDriver, session)
			r.mu.Unlock()
			if err != nil {
				return nil, err
			}
			if requestType == "goal.complete" && r.GoalCompletePurge != nil {
				r.GoalCompletePurge()
			}
			return json.Marshal(response)
		})
	}
	if r.CronStore == nil {
		return
	}
	for _, requestType := range []string{"rlm_heartbeat.list", "rlm_heartbeat.create", "rlm_heartbeat.update", "rlm_heartbeat.delete"} {
		requestType := requestType
		handlers.Register(requestType, func(payload HostRequestPayload) (json.RawMessage, error) {
			data, err := decodeRuntimePayload(payload.Data)
			if err != nil {
				return nil, err
			}
			actualType := requestType
			if value, ok := data["type"].(string); ok {
				actualType = value
			}
			outcome, err := HandleRlmHeartbeatHostRequest(actualType, data, r.CronStore, r.ActiveSessionID, r.Binding)
			if err != nil {
				return nil, err
			}
			if outcome.Mutation != nil && r.CronMutationHook != nil {
				r.CronMutationHook(*outcome.Mutation)
			}
			return json.Marshal(outcome.Response)
		})
	}
}
