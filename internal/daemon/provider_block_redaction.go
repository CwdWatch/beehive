package daemon

// RedactProviderBlockDetails removes user-only provider block diagnostics from a session reply.
func RedactProviderBlockDetails(reply map[string]any) {
	rows, ok := reply["messages"].([]any)
	if !ok {
		return
	}
	for _, row := range rows {
		if m, ok := row.(map[string]any); ok {
			redactDiagnosticMessage(m["message"])
		}
	}
}

// RedactContextProviderBlockDetails applies provider-block redaction to a context reply.
func RedactContextProviderBlockDetails(reply map[string]any) {
	context, ok := reply["context"].(map[string]any)
	if !ok {
		return
	}
	messages, ok := context["messages"].([]any)
	if !ok {
		return
	}
	for _, message := range messages {
		redactDiagnosticMessage(message)
	}
}

func redactDiagnosticMessage(value any) {
	message, ok := value.(map[string]any)
	if !ok {
		return
	}
	diagnostics, ok := message["diagnostics"].([]any)
	if !ok {
		return
	}
	for _, value := range diagnostics {
		d, ok := value.(map[string]any)
		if !ok {
			continue
		}
		details, ok := d["details"].(map[string]any)
		if !ok {
			continue
		}
		kind, _ := details["kind"].(string)
		if kind != "refusal" && kind != "safety" {
			continue
		}
		delete(d, "error")
		d["details"] = map[string]any{"kind": kind}
	}
}
