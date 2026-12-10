package daemon

func shouldClearWithdrawnProgressNote(session *SessionCore) bool {
	return session != nil && !session.Busy && len(session.steeringItems()) == 0 && len(session.followUpItems()) == 0
}

// clearWithdrawnProgressNoteAfterTransition invokes the engine only outside the session loop.
func (w *Worker) clearWithdrawnProgressNoteAfterTransition() {
	snapshot := w.coreSnapshot()
	if snapshot.Busy || snapshot.SteeringCount != 0 || snapshot.FollowUpCount != 0 {
		return
	}
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		engine.ClearProgressNote()
	}
}
