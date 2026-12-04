package daemon

import (
	"bufio"
	"encoding/json"
	"os"
)

// LastAssistantTextFromFile returns the newest non-empty assistant message text.
func LastAssistantTextFromFile(sessionFile string) string {
	file, err := os.Open(sessionFile)
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	var last string
	for scanner.Scan() {
		var row map[string]any
		if json.Unmarshal(scanner.Bytes(), &row) != nil || row["type"] != "message" {
			continue
		}
		message, ok := row["message"].(map[string]any)
		if !ok || message["role"] != "assistant" {
			continue
		}
		text := MessagePreviewText(message)
		if text != "" {
			last = text
		}
	}
	return last
}
