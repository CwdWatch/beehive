package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
)

func ReadJobsState(path string) CronJobsState {
	raw, err := os.ReadFile(path)
	if err != nil {
		return CronJobsState{Jobs: []AgentCronJob{}, Dispatches: []AgentCronDispatchRecord{}}
	}
	return decodeJobsState(raw)
}

func WriteJobsState(path string, state CronJobsState) error {
	if state.Jobs == nil {
		state.Jobs = []AgentCronJob{}
	}
	if state.Dispatches == nil {
		state.Dispatches = []AgentCronDispatchRecord{}
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(state); err != nil {
		return err
	}
	// encoding/json escapes these separators even with HTML escaping disabled;
	// serde_json writes them as UTF-8. Skip escaped backslashes in string data.
	encoded := buffer.Bytes()
	var serialized bytes.Buffer
	for i := 0; i < len(encoded); i++ {
		if encoded[i] == '\\' && i+1 < len(encoded) {
			if encoded[i+1] == '\\' {
				serialized.Write(encoded[i : i+2])
				i++
				continue
			}
			if i+6 <= len(encoded) && (string(encoded[i:i+6]) == `\u2028` || string(encoded[i:i+6]) == `\u2029`) {
				serialized.Write([]byte{0xe2, 0x80, 0xa8 + encoded[i+5] - '8'})
				i += 5
				continue
			}
		}
		serialized.WriteByte(encoded[i])
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, serialized.Bytes(), 0600)
}
