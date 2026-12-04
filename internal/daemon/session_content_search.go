package daemon

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// SearchSessionContent returns session ids with matching user or assistant text.
func SearchSessionContent(sessionDir, query string) []string {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	entries, err := os.ReadDir(sessionDir)
	if err != nil {
		return nil
	}
	var hits []string
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".jsonl" {
			continue
		}
		if id, ok := matchingSessionID(filepath.Join(sessionDir, e.Name()), needle); ok {
			hits = append(hits, id)
		}
	}
	return hits
}
func matchingSessionID(path, needle string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	if !scanner.Scan() {
		return "", false
	}
	var header map[string]any
	if json.Unmarshal(scanner.Bytes(), &header) != nil {
		return "", false
	}
	id, _ := header["id"].(string)
	if id == "" {
		return "", false
	}
	for scanner.Scan() {
		line := scanner.Bytes()
		if !strings.Contains(string(line), `"type":"message"`) {
			continue
		}
		var entry map[string]any
		if json.Unmarshal(line, &entry) != nil {
			continue
		}
		msg, ok := entry["message"].(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		if role != "user" && role != "assistant" {
			continue
		}
		text := sessionMessageText(msg["content"])
		if strings.Contains(strings.ToLower(text), needle) {
			return id, true
		}
	}
	return "", false
}
func sessionMessageText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, x := range v {
			if m, ok := x.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					if b.Len() > 0 {
						b.WriteByte(' ')
					}
					b.WriteString(t)
				}
			}
		}
		return b.String()
	}
	return ""
}
