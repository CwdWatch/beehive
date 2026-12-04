package daemon

// activeLifecycle classifies session visibility from runtime identity, transcript state, and activity.
func activeLifecycle(runtimeKind string, messageless, busy bool) string {
	if runtimeKind == "subagent" || !messageless || busy {
		return "live"
	}
	return "draft"
}
