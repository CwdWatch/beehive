package daemon

// RPCCompactionFrame builds the requested-compaction event, omitting optional
// fields when their Rust RPC counterparts would omit them.
func RPCCompactionFrame(kind string, instructions *string, result any) map[string]any {
	frame := map[string]any{"type": kind, "reason": "requested"}
	if kind == "compaction_start" {
		if instructions != nil {
			frame["customInstructions"] = *instructions
		}
		return frame
	}
	if result != nil {
		frame["result"] = result
	}
	frame["aborted"] = false
	frame["willRetry"] = false
	if instructions != nil {
		frame["customInstructions"] = *instructions
	}
	return frame
}
