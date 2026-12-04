package ai

import (
	"encoding/json"
	"fmt"
)

type CatalogModel struct {
	Slug         string
	Searchable   bool
	Priority     uint64
	DaybreakBlue bool
}

func ParseCodexModels(body []byte) ([]CatalogModel, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, err
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(root["models"], &rows); err != nil {
		return nil, fmt.Errorf("invalid Codex model catalog")
	}
	out := make([]CatalogModel, 0, len(rows))
	for _, row := range rows {
		var slug, visibility string
		var search bool
		if json.Unmarshal(row["slug"], &slug) != nil || slug == "" {
			continue
		}
		_ = json.Unmarshal(row["visibility"], &visibility)
		_ = json.Unmarshal(row["supports_search_tool"], &search)
		m := CatalogModel{Slug: slug, Searchable: visibility == "list" && search, Priority: ^uint64(0)}
		_ = json.Unmarshal(row["priority"], &m.Priority)
		var access map[string]json.RawMessage
		_ = json.Unmarshal(row["available_access_programs"], &access)
		var programs []string
		_ = json.Unmarshal(access["cyber"], &programs)
		for _, x := range programs {
			if x == "daybreak_blue" {
				m.DaybreakBlue = true
			}
		}
		out = append(out, m)
	}
	return out, nil
}
func ApplyDaybreak(body map[string]any, enabled bool) {
	if enabled {
		body["access_programs"] = map[string]string{"cyber": "daybreak_blue"}
	}
}
