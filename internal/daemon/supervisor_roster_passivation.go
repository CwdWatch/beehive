package daemon

import "encoding/json"

var passivatedTransientFields = []string{
	"activeSessionId", "directAttachedClients", "hasActiveHeartbeat", "hasRegisteredHeartbeat",
	"hasRegisteredCronJob", "hasRunningRlmChildren", "isBashRunning", "isRunningTools",
	"workerState", "workerPid",
}

// PassivatedSummary strips live worker state while preserving durable display fields.
func PassivatedSummary(summary json.RawMessage) (json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(summary, &object); err != nil {
		return summary, err
	}
	if object == nil {
		return summary, nil
	}
	var heartbeat, cron bool
	_ = json.Unmarshal(object["hasRegisteredHeartbeat"], &heartbeat)
	_ = json.Unmarshal(object["hasRegisteredCronJob"], &cron)
	for _, key := range passivatedTransientFields {
		delete(object, key)
	}
	object["activity"] = json.RawMessage(`"idle"`)
	object["isSessionActive"] = json.RawMessage(`false`)
	object["isStreaming"] = json.RawMessage(`false`)
	object["isCompacting"] = json.RawMessage(`false`)
	object["attachedClients"] = json.RawMessage(`0`)
	if heartbeat {
		object["hasRegisteredHeartbeat"] = json.RawMessage(`true`)
	}
	if cron {
		object["hasRegisteredCronJob"] = json.RawMessage(`true`)
	}
	if sessionID, ok := rawString(object["sessionId"]); ok {
		encoded, _ := json.Marshal(sessionID)
		object["id"] = encoded
	}
	normalizeDurableModel(object)
	encoded, err := json.Marshal(object)
	return encoded, err
}

func rawString(raw json.RawMessage) (string, bool) {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

func normalizeDurableModel(object map[string]json.RawMessage) {
	var model map[string]json.RawMessage
	if json.Unmarshal(object["model"], &model) != nil || model == nil {
		return
	}
	provider, ok := rawString(model["provider"])
	if !ok {
		return
	}
	if _, ok := rawString(model["modelId"]); ok {
		return
	}
	modelID, ok := rawString(model["id"])
	if !ok {
		return
	}
	object["model"], _ = json.Marshal(map[string]string{"provider": provider, "modelId": modelID})
}
