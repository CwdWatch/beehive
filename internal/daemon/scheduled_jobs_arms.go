package daemon

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/core"
)

// These worker arms implement the scheduled-surface RPC commands. They intentionally
// delegate persistence and heartbeat semantics to core.AgentCronJobStore.
func (w *Worker) handleCronList(payload map[string]any) map[string]any {
	if response := w.requireCreated("cron_list"); response != nil {
		return response
	}
	includeInactive, _ := payload["includeInactive"].(bool)
	selector, _ := payload["activeSessionId"].(string)
	w.bindCurrentStoreArtifact()
	jobs, err := w.scheduled.Store().List()
	if err != nil {
		return RPCError(nil, false, "cron_list", err.Error())
	}
	rows := make([]core.AgentCronJob, 0, len(jobs))
	for _, job := range jobs {
		if !includeInactive && job.Status != core.JobStatusActive && job.Status != core.JobStatusPaused {
			continue
		}
		if selector != "" && job.ActiveSessionID != selector {
			continue
		}
		rows = append(rows, job)
	}
	return RPCSuccess(nil, false, "cron_list", RPCResponseData{Present: true, Value: map[string]any{"jobs": rows}})
}

func (w *Worker) handleHeartbeatsList() map[string]any {
	if response := w.requireCreated("heartbeats_list"); response != nil {
		return response
	}
	summary := w.summaryInputsAndSnapshot()
	w.bindStoreArtifact(summary.Core)
	jobs, err := w.scheduled.Store().List()
	if err != nil {
		return RPCError(nil, false, "heartbeats_list", err.Error())
	}
	heartbeats := make([]map[string]any, 0)
	for _, job := range jobs {
		if !core.IsHeartbeatCronJob(job) || (job.Status != core.JobStatusActive && job.Status != core.JobStatusPaused) {
			continue
		}
		item := map[string]any{"job": job}
		if summary.SessionName != nil {
			item["sessionName"] = *summary.SessionName
		}
		if summary.FirstMessage != nil {
			item["firstMessage"] = *summary.FirstMessage
		}
		heartbeats = append(heartbeats, item)
	}
	return RPCSuccess(nil, false, "heartbeats_list", RPCResponseData{Present: true, Value: map[string]any{"heartbeats": heartbeats}})
}

func (w *Worker) handleHeartbeatManage(payload map[string]any) map[string]any {
	if response := w.requireCreated("heartbeat_manage"); response != nil {
		return response
	}
	active, _ := payload["activeSessionId"].(string)
	id, _ := payload["jobId"].(string)
	action, _ := payload["action"].(string)
	w.bindCurrentStoreArtifact()
	var job *core.AgentCronJob
	var err error
	if action == "edit" {
		var edit core.HeartbeatEdit
		raw, _ := json.Marshal(payload["edit"])
		if err = json.Unmarshal(raw, &edit); err == nil {
			job, err = w.scheduled.Store().EditHeartbeat(active, id, edit, core.NowMillis())
		}
	} else {
		mapped := core.HeartbeatManagementResume
		if action == "pause" {
			mapped = core.HeartbeatManagementPause
		} else if action == "stop" {
			mapped = core.HeartbeatManagementStop
		}
		job, err = w.scheduled.Store().ManageHeartbeatByID(active, id, mapped, core.NowMillis())
	}
	if err != nil {
		return RPCError(nil, false, "heartbeat_manage", err.Error())
	}
	if job == nil {
		return RPCError(nil, false, "heartbeat_manage", fmt.Sprintf("No active heartbeat found: %s", id))
	}
	if action == "pause" || action == "stop" || action == "edit" {
		w.scheduled.RemoveQueuedHeartbeatFollowUp(*job)
	}
	w.scheduled.Wake()
	return RPCSuccess(nil, false, "heartbeat_manage", RPCResponseData{Present: true, Value: map[string]any{"heartbeat": job}})
}

func (w *Worker) handleCronAdd(payload map[string]any) map[string]any {
	if response := w.requireCreated("cron_add"); response != nil {
		return response
	}
	binding := w.sessionJobBinding()
	if binding.SessionFile == "" {
		return RPCError(nil, false, "cron_add", "Cron jobs require a persisted session file")
	}
	prompt, _ := payload["prompt"].(string)
	schedule, _ := payload["schedule"].(string)
	input := core.CreateAgentCronJobInput{ActiveSessionID: binding.ActiveSessionID, SessionID: binding.SessionID, SessionFile: binding.SessionFile, Cwd: binding.Cwd, Prompt: prompt, ScheduleText: schedule, RuntimeKind: w.runtimeKind()}
	job, err := w.scheduled.Store().Create(input)
	if err != nil {
		return RPCError(nil, false, "cron_add", err.Error())
	}
	w.scheduled.Wake()
	return RPCSuccess(nil, false, "cron_add", RPCResponseData{Present: true, Value: map[string]any{"job": job}})
}

func (w *Worker) handleCronCancel(payload map[string]any) map[string]any {
	if response := w.requireCreated("cron_cancel"); response != nil {
		return response
	}
	id, _ := payload["jobId"].(string)
	w.bindCurrentStoreArtifact()
	job, err := w.scheduled.Store().Cancel(id, core.NowMillis())
	if err != nil {
		return RPCError(nil, false, "cron_cancel", err.Error())
	}
	if job == nil {
		return RPCError(nil, false, "cron_cancel", fmt.Sprintf("No cron job found: %s", id))
	}
	w.scheduled.RemoveQueuedHeartbeatFollowUp(*job)
	w.scheduled.Wake()
	return RPCSuccess(nil, false, "cron_cancel", RPCResponseData{Present: true, Value: map[string]any{"job": job}})
}

func (w *Worker) handleHeartbeatGet(payload map[string]any) map[string]any {
	if response := w.requireCreated("heartbeat_get"); response != nil {
		return response
	}
	active, _ := payload["activeSessionId"].(string)
	w.bindCurrentStoreArtifact()
	jobs, err := w.scheduled.Store().SessionHeartbeats()
	if err != nil {
		return RPCError(nil, false, "heartbeat_get", err.Error())
	}
	matches := make([]core.AgentCronJob, 0)
	for _, job := range jobs {
		if job.ActiveSessionID == active {
			matches = append(matches, job)
		}
	}
	var heartbeat *core.AgentCronJob
	for i := range matches {
		if heartbeat == nil || matches[i].UpdatedAt > heartbeat.UpdatedAt {
			heartbeat = &matches[i]
		}
	}
	return RPCSuccess(nil, false, "heartbeat_get", RPCResponseData{Present: true, Value: map[string]any{"heartbeat": heartbeat, "heartbeats": matches}})
}

func (w *Worker) handleHeartbeatSet(payload map[string]any) map[string]any {
	if response := w.requireCreated("heartbeat_set"); response != nil {
		return response
	}
	rawMode, _ := payload["deliveryMode"].(string)
	mode, err := core.NormalizeHeartbeatDeliveryMode(&rawMode)
	if err != nil {
		return RPCError(nil, false, "heartbeat_set", err.Error())
	}
	binding := w.sessionJobBinding()
	if binding.SessionFile == "" {
		return RPCError(nil, false, "heartbeat_set", "Heartbeats require a persisted session file")
	}
	prompt, _ := payload["prompt"].(string)
	schedule, _ := payload["schedule"].(string)
	normalized := core.NormalizeHeartbeatSchedule(&schedule)
	job, err := w.scheduled.Store().CreateHeartbeat(core.CreateAgentCronJobInput{ActiveSessionID: binding.ActiveSessionID, SessionID: binding.SessionID, SessionFile: binding.SessionFile, Cwd: binding.Cwd, RuntimeKind: w.runtimeKind(), DeliveryMode: mode, ScheduleText: normalized, Prompt: prompt})
	if err != nil {
		return RPCError(nil, false, "heartbeat_set", err.Error())
	}
	w.scheduled.Wake()
	return RPCSuccess(nil, false, "heartbeat_set", RPCResponseData{Present: true, Value: map[string]any{"heartbeat": job}})
}

func (w *Worker) handleHeartbeatUpdate(payload map[string]any) map[string]any {
	if response := w.requireCreated("heartbeat_update"); response != nil {
		return response
	}
	active, _ := payload["activeSessionId"].(string)
	action, _ := payload["action"].(string)
	w.bindCurrentStoreArtifact()
	var job *core.AgentCronJob
	var err error
	switch action {
	case "pause":
		job, err = w.scheduled.Store().PauseHeartbeat(active, core.NowMillis())
	case "resume":
		job, err = w.scheduled.Store().ResumeHeartbeat(active, core.NowMillis())
	default:
		job, err = w.scheduled.Store().ClearHeartbeat(active, core.NowMillis())
	}
	if err != nil {
		return RPCError(nil, false, "heartbeat_update", err.Error())
	}
	if job != nil && action != "resume" {
		w.scheduled.RemoveQueuedHeartbeatFollowUp(*job)
	}
	w.scheduled.Wake()
	return RPCSuccess(nil, false, "heartbeat_update", RPCResponseData{Present: true, Value: map[string]any{"heartbeat": job}})
}
