package daemon

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// These worker arms implement the scheduled-surface RPC commands. They intentionally
// delegate persistence and heartbeat semantics to core.AgentCronJobStore.
func scheduledStringPtr(value string) *string { return &value }

func scheduledUpdatedAtMillis(value string) int64 {
	if millis, err := strconv.ParseInt(value, 10, 64); err == nil {
		return millis
	}
	if timestamp, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return timestamp.UnixMilli()
	}
	return 0
}

func scheduledJobSelected(job core.AgentCronJob, includeInactive bool, selector *string) bool {
	if !includeInactive && job.Status != core.JobStatusActive && job.Status != core.JobStatusPaused {
		return false
	}
	return selector == nil || job.ActiveSessionID == *selector
}

func scheduledSessionHeartbeat(job core.AgentCronJob, activeSessionID string) bool {
	return job.ActiveSessionID == activeSessionID && job.Source != nil && *job.Source == "heartbeat" && (job.Status == core.JobStatusActive || job.Status == core.JobStatusPaused)
}

func (w *Worker) handleCronList(payload map[string]any) map[string]any {
	if err := w.requireCreated("cron_list"); err != nil {
		return RPCError(nil, false, "cron_list", err.Error())
	}
	includeInactive, _ := payload["includeInactive"].(bool)
	selectorValue, selectorPresent := payload["activeSessionId"]
	selector, selectorIsString := selectorValue.(string)
	var selectorFilter *string
	if selectorPresent && selectorIsString {
		selectorFilter = &selector
	}
	w.bindCurrentStoreArtifact()
	jobs, err := w.scheduled.Store().List()
	if err != nil {
		return RPCError(nil, false, "cron_list", err.Error())
	}
	rows := make([]core.AgentCronJob, 0, len(jobs))
	for _, job := range jobs {
		if !scheduledJobSelected(job, includeInactive, selectorFilter) {
			continue
		}
		rows = append(rows, job)
	}
	return RPCSuccess(nil, false, "cron_list", RPCResponseData{Present: true, Value: map[string]any{"jobs": rows}})
}

func (w *Worker) handleHeartbeatsList() map[string]any {
	if err := w.requireCreated("heartbeats_list"); err != nil {
		return RPCError(nil, false, "heartbeats_list", err.Error())
	}
	snapshot := w.coreSnapshot()
	store := snapshot.storeSnapshot()
	if snapshot.storeSlot != nil && store == nil {
		return RPCError(nil, false, "heartbeats_list", "Session store snapshot is not available")
	}
	if w.scheduled != nil && store != nil {
		RegisterSessionJobArtifact(w.scheduled.Store(), store.Path, store.SessionID, w.Config.AgentDir)
	}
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
		if store != nil && store.HasName {
			item["sessionName"] = store.Name
		}
		if store != nil && store.HasFirstMessage {
			item["firstMessage"] = store.FirstMessage
		}
		heartbeats = append(heartbeats, item)
	}
	return RPCSuccess(nil, false, "heartbeats_list", RPCResponseData{Present: true, Value: map[string]any{"heartbeats": heartbeats}})
}

// withdrawScheduledHeartbeat looks up a heartbeat before mutating its job record.
func (w *Worker) withdrawScheduledHeartbeat(active, id string) error {
	jobs, err := w.scheduled.Store().List()
	if err != nil {
		return err
	}
	var selected *core.AgentCronJob
	for _, current := range jobs {
		if current.ActiveSessionID != active || !core.IsHeartbeatCronJob(current) || current.Status == core.JobStatusCancelled || current.Status == core.JobStatusCompleted {
			continue
		}
		if id != "" && current.ID != id {
			continue
		}
		if id == "" && (current.Source == nil || *current.Source != "heartbeat") {
			continue
		}
		if id == "" && selected != nil {
			return fmt.Errorf("Multiple heartbeats: select one in /heartbeats.")
		}
		copy := current
		selected = &copy
	}
	if selected == nil {
		return nil
	}
	return w.scheduled.RemoveQueuedHeartbeatFollowUp(*selected)
}

func (w *Worker) handleHeartbeatManage(payload map[string]any) map[string]any {
	if err := w.requireCreated("heartbeat_manage"); err != nil {
		return RPCError(nil, false, "heartbeat_manage", err.Error())
	}
	active, _ := payload["activeSessionId"].(string)
	id, _ := payload["jobId"].(string)
	action, _ := payload["action"].(string)
	w.bindCurrentStoreArtifact()
	if action == "pause" || action == "stop" {
		if err := w.withdrawScheduledHeartbeat(active, id); err != nil {
			return RPCError(nil, false, "heartbeat_manage", err.Error())
		}
	}
	var job *core.AgentCronJob
	var err error
	if action == "edit" {
		raw, marshalErr := json.Marshal(payload["edit"])
		if marshalErr != nil {
			err = marshalErr
		} else {
			var edit core.HeartbeatEdit
			edit, err = ParseHeartbeatEdit(raw)
			if err == nil {
				_, _, err = core.ValidateHeartbeatEdit(edit, core.NowMillis())
			}
			if err == nil {
				err = w.withdrawScheduledHeartbeat(active, id)
			}
			if err == nil {
				job, err = w.scheduled.Store().EditHeartbeat(active, id, edit, core.NowMillis())
			}
		}
	} else {
		var mapped core.HeartbeatManagementAction
		switch action {
		case "pause":
			mapped = core.HeartbeatManagementPause
		case "resume":
			mapped = core.HeartbeatManagementResume
		case "stop":
			mapped = core.HeartbeatManagementStop
		default:
			return RPCError(nil, false, "heartbeat_manage", fmt.Sprintf("Unknown heartbeat action: %s", action))
		}
		job, err = w.scheduled.Store().ManageHeartbeat(active, id, mapped, core.NowMillis())
	}
	if err != nil {
		return RPCError(nil, false, "heartbeat_manage", err.Error())
	}
	if job == nil {
		return RPCError(nil, false, "heartbeat_manage", fmt.Sprintf("No active heartbeat found: %s", id))
	}
	if action == "pause" || action == "stop" || action == "edit" {
		if err := w.scheduled.RemoveQueuedHeartbeatFollowUp(*job); err != nil {
			return RPCError(nil, false, "heartbeat_manage", err.Error())
		}
	}
	w.scheduled.Wake()
	return RPCSuccess(nil, false, "heartbeat_manage", RPCResponseData{Present: true, Value: map[string]any{"heartbeat": job}})
}

func (w *Worker) handleCronAdd(payload map[string]any) map[string]any {
	if err := w.requireCreated("cron_add"); err != nil {
		return RPCError(nil, false, "cron_add", err.Error())
	}
	binding := w.sessionJobBinding()
	if binding.SessionFile == "" {
		return RPCError(nil, false, "cron_add", "Cron jobs require a persisted session file")
	}
	prompt, _ := payload["prompt"].(string)
	schedule, _ := payload["schedule"].(string)
	input := core.CreateAgentCronJobInput{ActiveSessionID: binding.ActiveSessionID, SessionID: binding.SessionID, SessionFile: binding.SessionFile, Cwd: binding.Cwd, Prompt: prompt, ScheduleText: schedule, RuntimeKind: scheduledStringPtr(w.runtimeKind())}
	job, err := w.scheduled.Store().Create(input)
	if err != nil {
		return RPCError(nil, false, "cron_add", err.Error())
	}
	w.scheduled.Wake()
	return RPCSuccess(nil, false, "cron_add", RPCResponseData{Present: true, Value: map[string]any{"job": job}})
}

func (w *Worker) handleCronCancel(payload map[string]any) map[string]any {
	if err := w.requireCreated("cron_cancel"); err != nil {
		return RPCError(nil, false, "cron_cancel", err.Error())
	}
	id, _ := payload["jobId"].(string)
	w.bindCurrentStoreArtifact()
	jobs, err := w.scheduled.Store().List()
	if err != nil {
		return RPCError(nil, false, "cron_cancel", err.Error())
	}
	for _, current := range jobs {
		if current.ID == id && core.IsHeartbeatCronJob(current) {
			if err := w.scheduled.RemoveQueuedHeartbeatFollowUp(current); err != nil {
				return RPCError(nil, false, "cron_cancel", err.Error())
			}
			break
		}
	}
	job, err := w.scheduled.Store().Cancel(id, core.NowMillis())
	if err != nil {
		return RPCError(nil, false, "cron_cancel", err.Error())
	}
	if job == nil {
		return RPCError(nil, false, "cron_cancel", fmt.Sprintf("No cron job found: %s", id))
	}
	if err := w.scheduled.RemoveQueuedHeartbeatFollowUp(*job); err != nil {
		return RPCError(nil, false, "cron_cancel", err.Error())
	}
	w.scheduled.Wake()
	return RPCSuccess(nil, false, "cron_cancel", RPCResponseData{Present: true, Value: map[string]any{"job": job}})
}

func (w *Worker) handleHeartbeatParse(payload map[string]any) map[string]any {
	if err := w.requireCreated("heartbeat_parse"); err != nil {
		return RPCError(nil, false, "heartbeat_parse", err.Error())
	}
	text, _ := payload["text"].(string)
	parsed, err := core.ParseHeartbeatCommand(text)
	if err != nil {
		return RPCError(nil, false, "heartbeat_parse", err.Error())
	}
	return RPCSuccess(nil, false, "heartbeat_parse", RPCResponseData{Present: true, Value: map[string]any{
		"action": parsed.Action, "schedule": parsed.Schedule, "instruction": parsed.Instruction, "deliveryMode": parsed.DeliveryMode,
	}})
}

func (w *Worker) handleHeartbeatGet(payload map[string]any) map[string]any {
	if err := w.requireCreated("heartbeat_get"); err != nil {
		return RPCError(nil, false, "heartbeat_get", err.Error())
	}
	active, _ := payload["activeSessionId"].(string)
	w.bindCurrentStoreArtifact()
	jobs, err := w.scheduled.Store().List()
	if err != nil {
		return RPCError(nil, false, "heartbeat_get", err.Error())
	}
	matches := make([]core.AgentCronJob, 0)
	for _, job := range jobs {
		if scheduledSessionHeartbeat(job, active) {
			matches = append(matches, job)
		}
	}
	var heartbeat *core.AgentCronJob
	for i := range matches {
		if heartbeat == nil || scheduledUpdatedAtMillis(matches[i].UpdatedAt) > scheduledUpdatedAtMillis(heartbeat.UpdatedAt) {
			heartbeat = &matches[i]
		}
	}
	return RPCSuccess(nil, false, "heartbeat_get", RPCResponseData{Present: true, Value: map[string]any{"heartbeat": heartbeat, "heartbeats": matches}})
}

func (w *Worker) handleHeartbeatSet(payload map[string]any) map[string]any {
	if err := w.requireCreated("heartbeat_set"); err != nil {
		return RPCError(nil, false, "heartbeat_set", err.Error())
	}
	rawMode, modeIsString := payload["deliveryMode"].(string)
	var modeInput *string
	if modeIsString {
		modeInput = &rawMode
	}
	mode, err := core.NormalizeHeartbeatDeliveryMode(modeInput)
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
	job, err := w.scheduled.Store().CreateHeartbeat(core.CreateAgentCronJobInput{ActiveSessionID: binding.ActiveSessionID, SessionID: binding.SessionID, SessionFile: binding.SessionFile, Cwd: binding.Cwd, RuntimeKind: scheduledStringPtr(w.runtimeKind()), DeliveryMode: mode, ScheduleText: normalized, Prompt: prompt})
	if err != nil {
		return RPCError(nil, false, "heartbeat_set", err.Error())
	}
	w.scheduled.Wake()
	return RPCSuccess(nil, false, "heartbeat_set", RPCResponseData{Present: true, Value: map[string]any{"heartbeat": job}})
}

func (w *Worker) handleHeartbeatUpdate(payload map[string]any) map[string]any {
	if err := w.requireCreated("heartbeat_update"); err != nil {
		return RPCError(nil, false, "heartbeat_update", err.Error())
	}
	active, _ := payload["activeSessionId"].(string)
	action, _ := payload["action"].(string)
	w.bindCurrentStoreArtifact()
	if action == "pause" || action == "clear" || action == "stop" {
		if err := w.withdrawScheduledHeartbeat(active, ""); err != nil {
			return RPCError(nil, false, "heartbeat_update", err.Error())
		}
	}
	var job *core.AgentCronJob
	var err error
	switch action {
	case "pause":
		job, err = w.scheduled.Store().PauseHeartbeat(active, core.NowMillis())
	case "resume":
		job, err = w.scheduled.Store().ResumeHeartbeat(active, core.NowMillis())
	case "clear", "stop":
		job, err = w.scheduled.Store().ClearHeartbeat(active, core.NowMillis())
	default:
		return RPCError(nil, false, "heartbeat_update", fmt.Sprintf("Unknown heartbeat action: %s", action))
	}
	if err != nil {
		return RPCError(nil, false, "heartbeat_update", err.Error())
	}
	if job != nil && action != "resume" {
		if err := w.scheduled.RemoveQueuedHeartbeatFollowUp(*job); err != nil {
			return RPCError(nil, false, "heartbeat_update", err.Error())
		}
	}
	w.scheduled.Wake()
	return RPCSuccess(nil, false, "heartbeat_update", RPCResponseData{Present: true, Value: map[string]any{"heartbeat": job}})
}
