package core

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
	"time"
)

// RlmHeartbeatMutation reports the scheduler work owed after a host mutation.
type RlmHeartbeatMutation struct {
	Job        AgentCronJob
	DropQueued bool
}
type RlmHeartbeatHostOutcome struct {
	Response map[string]any
	Mutation *RlmHeartbeatMutation
}

func RlmHeartbeatHostResponse(job AgentCronJob) map[string]any {
	mode := DeliveryModeSteer
	if job.DeliveryMode != nil {
		mode = *job.DeliveryMode
	}
	return map[string]any{"id": job.ID, "status": job.Status, "label": job.Label, "delivery_mode": mode, "instruction": job.Prompt, "schedule": job.Schedule, "created_at": job.CreatedAt, "updated_at": job.UpdatedAt, "next_run_at": job.NextRunAt, "last_run_at": job.LastRunAt, "last_error": job.LastError, "run_count": job.RunCount}
}

// HandleGoalHostRequest dispatches kernel goal requests while retaining state on the host.
func HandleGoalHostRequest(requestType string, payload map[string]any, driver *GoalDriver, session *SessionManager) (GoalHostResponse, error) {
	switch requestType {
	case "goal.get":
		return GoalHostResult(driver.StateWithCreationElapsed(), false), nil
	case "goal.create":
		objective, ok := payload["objective"].(string)
		if !ok {
			return GoalHostResponse{}, fmt.Errorf("goal.create objective must be a string")
		}
		var budget *uint64
		if v, exists := payload["token_budget"]; exists && v != nil {
			n, ok := v.(json.Number)
			if ok {
				u, e := n.Int64()
				if e == nil && u >= 0 {
					x := uint64(u)
					budget = &x
				}
			} else if f, ok := v.(float64); ok && f >= 0 && f == float64(uint64(f)) {
				x := uint64(f)
				budget = &x
			}
			if budget == nil {
				return GoalHostResponse{}, fmt.Errorf("goal.create token_budget must be an integer when provided")
			}
		}
		switch driver.State().Status {
		case types.GoalStatusActive:
			return GoalHostResponse{}, fmt.Errorf("cannot create a new goal because this thread already has an active goal; run `await goal.complete()` when it is achieved, or ask the user to clear it with /goal clear")
		case types.GoalStatusPaused:
			return GoalHostResponse{}, fmt.Errorf("cannot create a new goal because a paused goal exists; ask the user to resume it with /goal resume or clear it with /goal clear")
		case types.GoalStatusError:
			return GoalHostResponse{}, fmt.Errorf("cannot create a new goal because a failed goal still exists; ask the user to resume it with /goal resume or clear it with /goal clear")
		case types.GoalStatusBudgetLimited:
			return GoalHostResponse{}, fmt.Errorf("cannot create a new goal because a budget-limited goal exists; ask the user to resume it with /goal resume or clear it with /goal clear")
		}
		state, e := driver.Start(session, objective, budget)
		if e != nil {
			return GoalHostResponse{}, e
		}
		return GoalHostResult(state, false), nil
	case "goal.complete":
		if driver.State().Objective == nil || driver.State().Status == types.GoalStatusIdle {
			return GoalHostResponse{}, fmt.Errorf("cannot complete goal because this thread has no goal")
		}
		if e := driver.Complete(session); e != nil {
			return GoalHostResponse{}, e
		}
		return GoalHostResult(driver.StateWithCreationElapsed(), true), nil
	default:
		return GoalHostResponse{}, fmt.Errorf("unknown goal request type %q", requestType)
	}
}

// HandleRlmHeartbeatHostRequest dispatches session-scoped internal heartbeat requests.
func HandleRlmHeartbeatHostRequest(requestType string, payload map[string]any, store *AgentCronJobStore, activeSessionID string, binding SessionBinding) (RlmHeartbeatHostOutcome, error) {
	return handleRlmHeartbeatHostRequest(requestType, payload, store, activeSessionID, binding, nil)
}

func handleRlmHeartbeatHostRequest(requestType string, payload map[string]any, store *AgentCronJobStore, activeSessionID string, binding SessionBinding, before CronMutationHook) (RlmHeartbeatHostOutcome, error) {
	now := uint64(time.Now().UnixMilli())
	str := func(k string) (*string, error) {
		v, ok := payload[k]
		if !ok || v == nil {
			return nil, nil
		}
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("rlm_heartbeat.%s %s must be a string when provided", requestType, k)
		}
		return &s, nil
	}
	switch requestType {
	case "rlm_heartbeat.list":
		inactive, _ := payload["include_inactive"].(bool)
		jobs, e := store.ListRlmHeartbeats(activeSessionID, inactive)
		if e != nil {
			return RlmHeartbeatHostOutcome{}, e
		}
		out := []map[string]any{}
		for _, j := range jobs {
			out = append(out, RlmHeartbeatHostResponse(j))
		}
		return RlmHeartbeatHostOutcome{Response: map[string]any{"heartbeats": out}}, nil
	case "rlm_heartbeat.create":
		instruction, ok := payload["instruction"].(string)
		if !ok {
			return RlmHeartbeatHostOutcome{}, fmt.Errorf("rlm_heartbeat.create instruction must be a string")
		}
		interval, e := str("interval")
		if e != nil {
			return RlmHeartbeatHostOutcome{}, e
		}
		label, e := str("label")
		if e != nil {
			return RlmHeartbeatHostOutcome{}, e
		}
		if interval == nil {
			x := "every 5m"
			interval = &x
		}
		mode, e := heartbeatMode(requestType, payload)
		if e != nil {
			return RlmHeartbeatHostOutcome{}, e
		}
		source := "rlm_heartbeat"
		input := CreateAgentCronJobInput{ActiveSessionID: activeSessionID, SessionID: binding.SessionID, SessionFile: binding.SessionFile, Cwd: binding.Cwd, Prompt: instruction, ScheduleText: *interval, Label: label, Source: &source, DeliveryMode: mode, Now: &now}
		job, e := store.CreateRlmHeartbeat(input)
		if e != nil {
			return RlmHeartbeatHostOutcome{}, e
		}
		return RlmHeartbeatHostOutcome{Response: map[string]any{"heartbeat": RlmHeartbeatHostResponse(job)}, Mutation: &RlmHeartbeatMutation{Job: job}}, nil
	case "rlm_heartbeat.update", "rlm_heartbeat.delete":
		id, ok := payload["id"].(string)
		if !ok {
			return RlmHeartbeatHostOutcome{}, fmt.Errorf("%s id must be a string", requestType)
		}
		if requestType == "rlm_heartbeat.delete" {
			if err := beforeRlmHeartbeatWithdrawal(store, activeSessionID, id, before); err != nil {
				return RlmHeartbeatHostOutcome{}, err
			}
			job, e := store.DeleteRlmHeartbeat(activeSessionID, id, now)
			if e != nil {
				return RlmHeartbeatHostOutcome{}, e
			}
			var m *RlmHeartbeatMutation
			if job != nil {
				m = &RlmHeartbeatMutation{Job: *job, DropQueued: true}
			}
			return RlmHeartbeatHostOutcome{Response: map[string]any{"heartbeat": heartbeatOrNil(job)}, Mutation: m}, nil
		}
		instruction, e := str("instruction")
		if e != nil {
			return RlmHeartbeatHostOutcome{}, e
		}
		interval, e := str("interval")
		if e != nil {
			return RlmHeartbeatHostOutcome{}, e
		}
		label, e := str("label")
		if e != nil {
			return RlmHeartbeatHostOutcome{}, e
		}
		mode, e := heartbeatMode(requestType, payload)
		if e != nil {
			return RlmHeartbeatHostOutcome{}, e
		}
		var status *RlmHeartbeatStatusUpdate
		if raw, exists := payload["status"]; exists && raw != nil {
			s, ok := raw.(string)
			if !ok || (s != "pause" && s != "resume") {
				return RlmHeartbeatHostOutcome{}, fmt.Errorf("rlm_heartbeat.update status must be \"pause\" or \"resume\" when provided")
			}
			v := RlmHeartbeatStatusUpdate(s)
			status = &v
		}
		if instruction == nil && interval == nil && label == nil && mode == nil && status == nil {
			return RlmHeartbeatHostOutcome{}, fmt.Errorf("rlm_heartbeat.update requires at least one field to update")
		}
		drop := instruction != nil || interval != nil || mode != nil || (status != nil && *status == RlmHeartbeatPause)
		if drop {
			if instruction != nil && strings.TrimSpace(*instruction) == "" {
				return RlmHeartbeatHostOutcome{}, fmt.Errorf("RLM heartbeat update rejected (empty instruction or non-recurring schedule)")
			}
			if interval != nil {
				schedule, _, err := ParseAgentCronSchedule(*interval, now)
				if err != nil || schedule.Kind == ScheduleKindOnce {
					return RlmHeartbeatHostOutcome{}, fmt.Errorf("RLM heartbeat update rejected (empty instruction or non-recurring schedule)")
				}
			}
			if err := beforeRlmHeartbeatWithdrawal(store, activeSessionID, id, before); err != nil {
				return RlmHeartbeatHostOutcome{}, err
			}
		}
		job, e := store.UpdateRlmHeartbeat(activeSessionID, id, RlmHeartbeatUpdate{Prompt: instruction, ScheduleText: interval, Label: label, Status: status, DeliveryMode: mode, Now: &now})
		if e != nil {
			return RlmHeartbeatHostOutcome{}, e
		}
		var m *RlmHeartbeatMutation
		if job != nil {
			m = &RlmHeartbeatMutation{Job: *job, DropQueued: drop}
		}
		return RlmHeartbeatHostOutcome{Response: map[string]any{"heartbeat": heartbeatOrNil(job)}, Mutation: m}, nil
	default:
		return RlmHeartbeatHostOutcome{}, fmt.Errorf("unknown RLM heartbeat request type %q", requestType)
	}
}
func beforeRlmHeartbeatWithdrawal(store *AgentCronJobStore, activeSessionID, id string, before CronMutationHook) error {
	if before == nil {
		return nil
	}
	jobs, err := store.ListRlmHeartbeats(activeSessionID, true)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if job.ID == id && job.Status != JobStatusCancelled && job.Status != JobStatusCompleted {
			return before(RlmHeartbeatMutation{Job: job, DropQueued: true})
		}
	}
	return nil
}

func heartbeatMode(req string, p map[string]any) (*DeliveryMode, error) {
	v, ok := p["delivery_mode"]
	if !ok || v == nil {
		return nil, nil
	}
	s, ok := v.(string)
	if !ok || (s != "steer" && s != "follow_up") {
		return nil, fmt.Errorf("rlm_heartbeat.%s delivery_mode must be \"steer\" or \"follow_up\" when provided", req)
	}
	m := DeliveryMode(s)
	return &m, nil
}
func heartbeatOrNil(j *AgentCronJob) any {
	if j == nil {
		return nil
	}
	return RlmHeartbeatHostResponse(*j)
}
