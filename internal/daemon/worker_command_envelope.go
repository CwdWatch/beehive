package daemon

import "encoding/json"

type workerCommandHeader struct {
	CommandType string
	RequestID   string
}

// decodeWorkerCommandHeader matches the worker's JSON value lookups: only exact
// keys with string values are used; missing or non-string values default to empty.
func decodeWorkerCommandHeader(raw []byte) (workerCommandHeader, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return workerCommandHeader{}, err
	}
	fields, _ := value.(map[string]any)
	command, _ := fields["commandType"].(string)
	id, _ := fields["requestId"].(string)
	return workerCommandHeader{CommandType: command, RequestID: id}, nil
}
