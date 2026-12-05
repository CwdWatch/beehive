package daemon

import (
	"encoding/json"
	"slices"
	"sort"

	"github.com/csmoke66/beehive/internal/types"
)

type CatalogModel struct {
	Provider string          `json:"provider"`
	ID       string          `json:"id"`
	Raw      json.RawMessage `json:"-"`
	model    types.Model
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
	DaybreakTarget(model CatalogModel) bool
	DaybreakLogin(model CatalogModel) (token string, ok bool)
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
	availableModels := h.Operations.AvailableModels()
	available := make(map[string]bool)
	for _, model := range availableModels {
		available[model.Provider+"/"+model.ID] = true
	}
	var payload map[string]any
	if err := json.Unmarshal(catalogPayload(models, available, allowed), &payload); err != nil {
		return map[string]any{"success": false, "command": command, "error": err.Error()}
	}
	payload["daybreakBlueModels"] = h.daybreakBadges(availableModels, policy)
	return map[string]any{"success": true, "command": command, "data": payload}
}

func (h *ModelCatalogHandler) daybreakBadges(available []CatalogModel, policy DaemonAllowlist) []string {
	byProvider := make(map[string][]string)
	badges := []string{}
	for _, model := range available {
		if !policy.AllowsModel(model.Provider, model.ID) || !h.Operations.DaybreakTarget(model) {
			continue
		}
		ids, cached := byProvider[model.Provider]
		if !cached {
			if token, ok := h.Operations.DaybreakLogin(model); ok {
				ids = h.Operations.DaybreakModelIDs(token)
			}
			byProvider[model.Provider] = ids
		}
		if slices.Contains(ids, model.ID) {
			badges = append(badges, model.Provider+"/"+model.ID)
		}
	}
	sort.Strings(badges)
	return badges
}
