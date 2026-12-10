package daemon

import "github.com/csmoke66/beehive/internal/core"

// RouteHeartbeatFire admits a heartbeat to the live inbox, or leaves it for the direct lane.
func (w *Worker) RouteHeartbeatFire(job core.AgentCronJob) bool {
	if w == nil {
		return false
	}
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok || engine == nil || !inbox_enabled(engine.CWD(), engine.config.AgentDir) {
		return false
	}
	inbox := engine.Inbox()
	if inbox == nil {
		return false
	}
	row := core.CreateHeartbeatPromptMessage(job, core.NowMillis())
	fields, ok := core.HeartbeatNoticeFields(job.ID, row)
	if !ok {
		return false
	}
	w.lockCore()
	ready := w.Core != nil && w.Core.Created && !w.Core.ShutdownRequested && job.Status == core.JobStatusActive
	w.unlockCore()
	if !ready {
		return false
	}
	lane := LaneSteering
	if job.DeliveryMode != nil && *job.DeliveryMode == core.DeliveryModeFollowUp {
		lane = LaneFollowUp
	}
	_, err := w.AdmitInboxNotice(inbox, engine, fields, lane, engine.SessionIsClosed)
	return err == nil
}
