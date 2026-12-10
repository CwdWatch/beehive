package core

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// FactoryHostConfig captures the session facts used for factory model preflight.
type FactoryHostConfig struct {
	AgentDir, GlobalHarnessDir string
	LocalHarnessDir            *string
	Group                      *GroupLookup
	SessionModel               *agent.Model
	AllowedModels              []string
}

// FactoryHost bridges daemon factory activity requests to the kernel.
type FactoryHost struct{ Config FactoryHostConfig }

func NewFactoryHost(config FactoryHostConfig) *FactoryHost { return &FactoryHost{Config: config} }

// FactoryActivityRequest is a validated factory activity command.
type FactoryActivityRequest struct {
	Action        string
	RunID, SpecID *string
	TimeoutMS     *uint64
}

// ParseFactoryActivityRequest validates the action and its required IDs.
func ParseFactoryActivityRequest(action string, runID, specID *string, timeoutMS *uint64) (FactoryActivityRequest, error) {
	valid := map[string]bool{"graph": true, "status": true, "watch": true, "run": true, "stop": true, "resume": true}
	if !valid[action] {
		return FactoryActivityRequest{}, fmt.Errorf("unknown factory activity action")
	}
	if action == "run" && (specID == nil || strings.TrimSpace(*specID) == "") {
		return FactoryActivityRequest{}, fmt.Errorf("factory activity run requires specId")
	}
	if action != "graph" && action != "run" && (runID == nil || strings.TrimSpace(*runID) == "") {
		return FactoryActivityRequest{}, fmt.Errorf("factory activity %s requires runId", action)
	}
	if timeoutMS != nil && *timeoutMS > 60000 {
		return FactoryActivityRequest{}, fmt.Errorf("factory activity timeoutMs must be at most 60000")
	}
	if runID != nil && strings.TrimSpace(*runID) == "" {
		runID = nil
	}
	if specID != nil && strings.TrimSpace(*specID) == "" {
		specID = nil
	}
	return FactoryActivityRequest{Action: action, RunID: runID, SpecID: specID, TimeoutMS: timeoutMS}, nil
}

// PreflightRun checks every declared factory model before a run can spawn children.
func (h *FactoryHost) PreflightRun(ctx context.Context, specID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	selectors := h.specModelSelectors(specID)
	if len(selectors) == 0 {
		return nil
	}
	registry := NewFileModelRegistry(NewFileAuthStorage(h.Config.AgentDir, NewProviderOAuth()), filepath.Join(h.Config.AgentDir, "models.json"))
	searchable := registry.GetRlmSearchableModels()
	for _, selector := range selectors {
		model := resolveFactoryDeclaredModel(searchable, selector)
		if model == nil {
			model = h.sessionModelFallback(registry, selector)
		}
		if model == nil {
			return fmt.Errorf("requested factory model %q is unavailable", selector)
		}
		pinned := strings.ToLower(model.Provider + "/" + model.ID)
		if h.Config.AllowedModels != nil && !ModelAllowed(pinned, h.Config.AllowedModels) {
			return fmt.Errorf("requested factory model %q is blocked by the model allowlist", pinned)
		}
		resolved := registry.GetAPIKeyAndHeaders(model, nil)
		if !resolved.OK {
			message := "no credential found"
			if resolved.Error != nil {
				message = *resolved.Error
			}
			return fmt.Errorf("model %q is not authenticated: %s", model.Provider+"/"+model.ID, message)
		}
	}
	return nil
}

func (h *FactoryHost) sessionModelFallback(registry *ModelRegistry, selector string) *types.Model {
	sessionModel := h.Config.SessionModel
	if sessionModel == nil {
		return nil
	}
	full := sessionModel.Provider + "/" + sessionModel.ID
	if !strings.EqualFold(strings.TrimSpace(selector), full) && !isFactoryShortFormSelector(selector, full) {
		return nil
	}
	status := registry.GetProviderAuthStatus(sessionModel.Provider)
	if status.Source != nil && *status.Source == AuthSourceStale {
		return nil
	}
	if status.Label != nil && strings.EqualFold(*status.Label, "expired") {
		return nil
	}
	return &types.Model{Provider: sessionModel.Provider, ID: sessionModel.ID, Name: sessionModel.Name, BaseURL: sessionModel.BaseURL}
}

func (h *FactoryHost) specModelSelectors(specID string) []string {
	scope, id := splitFactoryHarnessScope(specID)
	global := LoadHarnessState(h.Config.GlobalHarnessDir, HarnessScopeGlobal)
	var local *HarnessState
	if h.Config.LocalHarnessDir != nil {
		state := LoadHarnessState(*h.Config.LocalHarnessDir, HarnessScopeLocal)
		local = &state
	}
	var group *HarnessState
	if h.Config.Group != nil {
		if resolved, ok := h.Config.Group.Resolve(); ok {
			state := LoadHarnessState(resolved.Dir, HarnessScopeGroup)
			group = &state
		}
	}
	var entry *HarnessEntry
	switch scope {
	case HarnessScopeLocal:
		entry = factoryEntry(local, id)
	case HarnessScopeGroup:
		entry = factoryEntry(group, id)
	case HarnessScopeGlobal:
		entry = factoryEntry(&global, id)
	default:
		entry = factoryEntry(local, id)
		if entry == nil {
			entry = factoryEntry(group, id)
		}
		if entry == nil {
			entry = factoryEntry(&global, id)
		}
	}
	if entry == nil {
		return nil
	}
	arguments := entry.Arguments
	machine, hasMachine := arguments["machine"]
	var definition any
	if hasMachine && machine != nil {
		definition = machine
	} else {
		definition = arguments["dag"]
	}
	object, ok := definition.(map[string]any)
	if !ok {
		return []string{}
	}
	statesValue, exists := object["states"]
	if !exists {
		statesValue = object["nodes"]
	}
	states, ok := statesValue.([]any)
	if !ok {
		return nil
	}
	subagents := make([]scopedFactoryEntry, 0)
	if local != nil {
		addFactorySubagents(&subagents, *local, HarnessScopeLocal)
	}
	if global.Entries != nil {
		addFactorySubagents(&subagents, global, HarnessScopeGlobal)
	}
	selectors := make([]string, 0)
	for _, rawState := range states {
		state, ok := rawState.(map[string]any)
		if !ok {
			continue
		}
		subagent, exists := state["subagent"]
		if !exists {
			continue
		}
		var model string
		if inline, ok := subagent.(map[string]any); ok {
			model, _ = inline["model"].(string)
		} else if reference, ok := subagent.(string); ok {
			model = resolveFactorySubagentModel(subagents, reference)
		}
		model = strings.TrimSpace(model)
		if model != "" && !slices.Contains(selectors, model) {
			selectors = append(selectors, model)
		}
	}
	return selectors
}

type scopedFactoryEntry struct {
	scope HarnessScope
	entry HarnessEntry
}

func factoryEntry(state *HarnessState, id string) *HarnessEntry {
	if state == nil {
		return nil
	}
	entry, ok := state.Entries[RefinementKindFactory][id]
	if !ok {
		return nil
	}
	return &entry
}

func addFactorySubagents(entries *[]scopedFactoryEntry, state HarnessState, scope HarnessScope) {
	for _, entry := range state.Entries[RefinementKindSubagent] {
		*entries = append(*entries, scopedFactoryEntry{scope: scope, entry: entry})
	}
}

func resolveFactorySubagentModel(entries []scopedFactoryEntry, reference string) string {
	scope, id := splitFactoryHarnessScope(reference)
	allows := func(candidate HarnessScope) bool { return scope == "" || scope == candidate }
	for _, tier := range []HarnessScope{HarnessScopeLocal, HarnessScopeGlobal} {
		if !allows(tier) {
			continue
		}
		for _, candidate := range entries {
			if candidate.scope == tier && candidate.entry.ID == id {
				if model, ok := candidate.entry.Metadata["model"].(string); ok {
					return model
				}
				return ""
			}
		}
		titled := make([]HarnessEntry, 0)
		for _, candidate := range entries {
			if candidate.scope == tier && candidate.entry.Title == id {
				titled = append(titled, candidate.entry)
			}
		}
		sort.Slice(titled, func(i, j int) bool {
			if titled[i].Path != titled[j].Path {
				return titled[i].Path < titled[j].Path
			}
			return titled[i].ID < titled[j].ID
		})
		if len(titled) > 0 {
			if model, ok := titled[0].Metadata["model"].(string); ok {
				return model
			}
			return ""
		}
	}
	return ""
}

func splitFactoryHarnessScope(id string) (HarnessScope, string) {
	for _, scope := range []HarnessScope{HarnessScopeLocal, HarnessScopeGroup, HarnessScopeGlobal} {
		prefix := string(scope) + ":"
		if strings.HasPrefix(id, prefix) {
			return scope, strings.TrimPrefix(id, prefix)
		}
	}
	return "", id
}

func resolveFactoryDeclaredModel(models []types.Model, selector string) *types.Model {
	selector = strings.TrimSpace(selector)
	for i := range models {
		if strings.EqualFold(selector, models[i].Provider+"/"+models[i].ID) {
			return &models[i]
		}
	}
	var matches []int
	for i := range models {
		if isFactoryShortFormSelector(selector, models[i].Provider+"/"+models[i].ID) {
			matches = append(matches, i)
		}
	}
	if len(matches) != 1 {
		return nil
	}
	return &models[matches[0]]
}

func isFactoryShortFormSelector(reference, selector string) bool {
	reference = strings.TrimSpace(reference)
	selector = strings.TrimSpace(selector)
	return strings.EqualFold(selector, reference) || strings.HasSuffix(strings.ToLower(selector), "/"+strings.ToLower(reference))
}
