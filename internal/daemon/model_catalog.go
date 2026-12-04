package daemon

import (
	"encoding/json"
	"sort"
	"strings"
)

type CatalogModel struct {
	Provider string          `json:"provider"`
	ID       string          `json:"id"`
	Raw      json.RawMessage `json:"-"`
}

// CatalogPayload filters the catalog by policy and returns canonical provider/id order.
func catalogPayload(models []CatalogModel, available map[string]bool, allowed map[string]bool) json.RawMessage {
	entries := make([]CatalogModel, 0, len(models))
	providers := map[string]bool{}
	for _, m := range models {
		key := m.Provider + "/" + m.ID
		if allowed != nil && !allowed[key] {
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

// ModelCatalogOperations supplies readiness, registry, policy-adjacent, and optional badge operations.
// Implementations should return model snapshots with canonical wire JSON in Raw.
type ModelCatalogOperations interface {
	RequireCreated(command string) error
	AllModels() []CatalogModel
	AvailableModels() []CatalogModel
	DaybreakEnabled() bool
	DaybreakTarget(model CatalogModel) bool
	DaybreakLogin(provider string) (token string, ok bool)
	DaybreakModelIDs(token string) []string
}

// ModelCatalogHandler owns the worker-facing policy and readiness seams for the picker.
type ModelCatalogHandler struct {
	Policy     DaemonAllowlist
	Operations ModelCatalogOperations
}

// HandleGetModelCatalog builds the Rust-compatible picker response from the live registry.
func (h *ModelCatalogHandler) HandleGetModelCatalog() map[string]any {
	const command = "get_model_catalog"
	if h.Operations != nil {
		if err := h.Operations.RequireCreated(command); err != nil {
			return map[string]any{"success": false, "command": command, "error": err.Error()}
		}
	}
	if h.Operations == nil {
		return map[string]any{"success": false, "command": command, "error": "model registry is unavailable"}
	}
	policy := h.Policy
	models := h.Operations.AllModels()
	allowed := map[string]bool(nil)
	if policy.Kind != AllowlistUnrestricted {
		allowed = make(map[string]bool)
		for _, model := range models {
			key := model.Provider + "/" + model.ID
			allowed[key] = policy.AllowsModel(model.Provider, model.ID)
		}
	}
	available := make(map[string]bool)
	for _, model := range h.Operations.AvailableModels() {
		available[model.Provider+"/"+model.ID] = true
	}
	var payload map[string]any
	if err := json.Unmarshal(catalogPayload(models, available, allowed), &payload); err != nil {
		return map[string]any{"success": false, "command": command, "error": err.Error()}
	}
	if h.Operations.DaybreakEnabled() {
		badges, _ := h.daybreakBadges(available, policy)
		payload["daybreakBlueModels"] = badges
	}
	return map[string]any{"success": true, "command": command, "data": payload}
}

func (h *ModelCatalogHandler) daybreakBadges(available map[string]bool, policy DaemonAllowlist) ([]string, bool) {
	byProvider := make(map[string][]string)
	seenProvider := make(map[string]bool)
	targets := make(map[string]bool)
	for key := range available {
		provider, id, ok := strings.Cut(key, "/")
		if !ok || !policy.AllowsModel(provider, id) {
			continue
		}
		model := CatalogModel{Provider: provider, ID: id}
		if !h.Operations.DaybreakTarget(model) {
			continue
		}
		targets[key] = true
		if !seenProvider[provider] {
			seenProvider[provider] = true
			if token, ok := h.Operations.DaybreakLogin(provider); ok {
				byProvider[provider] = h.Operations.DaybreakModelIDs(token)
			}
		}
	}
	if len(seenProvider) == 0 {
		return []string{}, false
	}
	var badges []string
	for provider, ids := range byProvider {
		for _, id := range ids {
			if targets[provider+"/"+id] && policy.AllowsModel(provider, id) {
				badges = append(badges, provider+"/"+id)
			}
		}
	}
	sort.Strings(badges)
	return badges, true
}
