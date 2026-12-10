package daemon

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
)

// searchSessionContent returns session ids with matching user or assistant text.
func searchSessionContent(home, query string) []string {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		return nil
	}
	rows, err := store.List(context.Background(), nil)
	if err != nil {
		return nil
	}
	var hits []string
	for _, row := range rows {
		if row.ParentID != nil {
			continue
		}
		lines, _, err := store.Lines(context.Background(), row.ID, 0)
		if err != nil {
			continue
		}
		for _, line := range lines {
			var entry map[string]any
			if json.Unmarshal([]byte(line), &entry) != nil || entry["type"] != "message" {
				continue
			}
			msg, ok := entry["message"].(map[string]any)
			if !ok {
				continue
			}
			role, _ := msg["role"].(string)
			if (role == "user" || role == "assistant") && strings.Contains(strings.ToLower(sessionMessageText(msg["content"])), needle) {
				hits = append(hits, row.ID)
				break
			}
		}
	}
	return hits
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
