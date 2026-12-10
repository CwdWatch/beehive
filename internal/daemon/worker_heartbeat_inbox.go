package daemon

import "github.com/csmoke66/beehive/internal/core"

// RouteHeartbeatFire admits a heartbeat to the live inbox, or leaves it for the direct lane.
func (w *Worker) RouteHeartbeatFire(job core.AgentCronJob, dispatchID string) (bool, error) {
	if w == nil {
		return false, nil
	}
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok || engine == nil || !inbox_enabled(engine.CWD(), engine.config.AgentDir) {
		return false, nil
	}
	inbox := engine.Inbox()
	if inbox == nil || engine.SessionIsClosed() {
		return false, nil
	}
	row := core.CreateHeartbeatPromptMessage(job, core.NowMillis())
	fields, ok := core.HeartbeatNoticeFields(job.ID, row)
	if !ok {
		return false, nil
	}
	if dispatchID != "" {
		meta, _ := fields.Meta.(map[string]any)
		copyMeta := make(map[string]any, len(meta)+1)
		for key, value := range meta {
			copyMeta[key] = value
		}
		copyMeta["mailboxInputId"] = "scheduled:" + dispatchID
		fields.Meta = copyMeta
	}
	w.lockCore()
	ready := w.Core != nil && w.Core.Created && !w.Core.ShutdownRequested && job.Status == core.JobStatusActive
	w.unlockCore()
	if !ready {
		return false, nil
	}
	lane := LaneSteering
	if job.DeliveryMode != nil && *job.DeliveryMode == core.DeliveryModeFollowUp {
		lane = LaneFollowUp
	}
	_, err := w.AdmitInboxNotice(inbox, engine, fields, lane, engine.SessionIsClosed)
	return err == nil, err
}
