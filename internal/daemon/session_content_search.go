package daemon

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// searchSessionContent returns session ids with matching user or assistant text.
func searchSessionContent(sessionDir, query string) []string {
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
	reader := bufio.NewReader(f)
	readNonempty := func() ([]byte, error) {
		for {
			line, e := reader.ReadBytes('\n')
			if strings.TrimSpace(string(line)) != "" {
				return line, nil
			}
			if e != nil {
				return nil, e
			}
		}
	}
	headerLine, err := readNonempty()
	if err != nil {
		return "", false
	}
	var header map[string]any
	if json.Unmarshal(headerLine, &header) != nil || header["type"] != "session" {
		return "", false
	}
	id, _ := header["id"].(string)
	if id == "" {
		return "", false
	}
	for {
		line, e := reader.ReadBytes('\n')
		if strings.TrimSpace(string(line)) != "" {
			var entry map[string]any
			if json.Unmarshal(line, &entry) == nil && entry["type"] == "message" {
				if msg, ok := entry["message"].(map[string]any); ok {
					role, _ := msg["role"].(string)
					if (role == "user" || role == "assistant") && strings.Contains(strings.ToLower(sessionMessageText(msg["content"])), needle) {
						return id, true
					}
				}
			}
		}
		if e != nil {
			return "", false
		}
	}
}

func sessionMessageText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var blocks []string
		for _, x := range v {
			if m, ok := x.(map[string]any); ok {
				if kind, ok := m["type"].(string); ok && kind == "text" {
					if text, ok := m["text"].(string); ok {
						blocks = append(blocks, text)
					}
				}
			}
		}
		return strings.Join(blocks, " ")
	}
	return ""
}
