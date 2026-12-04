package daemon

import (
	"encoding/json"
	"sort"
)

type CatalogModel struct {
	Provider string          `json:"provider"`
	ID       string          `json:"id"`
	Raw      json.RawMessage `json:"-"`
}

// CatalogPayload filters the catalog by policy and returns canonical provider/id order.
func CatalogPayload(models []CatalogModel, available map[string]bool, allowed map[string]bool) json.RawMessage {
	entries := make([]CatalogModel, 0, len(models))
	providers := map[string]bool{}
	for _, m := range models {
		key := m.Provider + "/" + m.ID
		if len(allowed) > 0 && !allowed[key] {
			continue
		}
		entries = append(entries, m)
		if available[key] {
			providers[m.Provider] = true
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Provider != entries[j].Provider {
			return entries[i].Provider < entries[j].Provider
		}
		return entries[i].ID < entries[j].ID
	})
	ps := make([]string, 0, len(providers))
	for p := range providers {
		ps = append(ps, p)
	}
	sort.Strings(ps)
	values := make([]json.RawMessage, 0, len(entries))
	for _, m := range entries {
		if len(m.Raw) > 0 {
			values = append(values, m.Raw)
		} else {
			b, _ := json.Marshal(m)
			values = append(values, b)
		}
	}
	out, _ := json.Marshal(struct {
		Models              []json.RawMessage `json:"models"`
		ConfiguredProviders []string          `json:"configuredProviders"`
	}{values, ps})
	return out
}
