package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const (
	HARNESS_STATE_DIR_NAME       = "harness"
	REFINEMENT_HISTORY_FILE_NAME = "refinement_history.jsonl"
	FACTORY_SETTINGS_FILE_NAME   = "settings.json"
	FACTORY_DISABLED_MESSAGE     = "the factory is disabled; enable it in /settings"
)

var REFINEMENT_KINDS = []string{"prompt", "memory", "skill", "subagent", "factory"}

type RefinementKind string

const (
	RefinementKindPrompt   RefinementKind = "prompt"
	RefinementKindMemory   RefinementKind = "memory"
	RefinementKindSkill    RefinementKind = "skill"
	RefinementKindSubagent RefinementKind = "subagent"
	RefinementKindFactory  RefinementKind = "factory"
)

type RefinementAction string

const (
	RefinementActionCreate RefinementAction = "create"
	RefinementActionUpdate RefinementAction = "update"
	RefinementActionDelete RefinementAction = "delete"
)

type HarnessScope string

const (
	HarnessScopeLocal  HarnessScope = "local"
	HarnessScopeGroup  HarnessScope = "group"
	HarnessScopeGlobal HarnessScope = "global"
)

type HarnessEntry struct {
	ID        string         `json:"id"`
	Kind      RefinementKind `json:"kind"`
	Title     string         `json:"title"`
	Content   string         `json:"content"`
	Path      string         `json:"path"`
	Scope     *HarnessScope  `json:"scope,omitempty"`
	Reference map[string]any `json:"reference"`
	Arguments map[string]any `json:"arguments"`
	Metadata  map[string]any `json:"metadata"`
	Source    string         `json:"source"`
	CreatedAt string         `json:"created_at"`
	UpdatedAt string         `json:"updated_at"`
	Version   uint64         `json:"version"`
	jsonOrder harnessEntryJSONOrder
}
type HarnessRefinementEvent struct {
	ID        string   `json:"id"`
	Trigger   string   `json:"trigger"`
	Changes   []string `json:"changes"`
	Evidence  string   `json:"evidence"`
	Outcome   string   `json:"outcome"`
	CreatedAt string   `json:"created_at"`
}
type HarnessState struct {
	Schema      uint64                                     `json:"schema"`
	Entries     map[RefinementKind]map[string]HarnessEntry `json:"entries"`
	Refinements []HarnessRefinementEvent                   `json:"refinements"`
}
type AppliedRefinementEdit struct {
	Action    RefinementAction `json:"action"`
	Kind      RefinementKind   `json:"kind"`
	ID        string           `json:"id"`
	Title     *string          `json:"title,omitempty"`
	Content   *string          `json:"content,omitempty"`
	Path      *string          `json:"path,omitempty"`
	Reference map[string]any   `json:"reference,omitempty"`
	Arguments map[string]any   `json:"arguments,omitempty"`
	Metadata  map[string]any   `json:"metadata,omitempty"`
	Before    *HarnessEntry    `json:"before,omitempty"`
	After     *HarnessEntry    `json:"after,omitempty"`
	Applied   bool             `json:"applied"`
	Error     *string          `json:"error,omitempty"`
	Reason    string           `json:"reason,omitempty"`
}
type RefinementResult struct {
	ID               string                  `json:"id"`
	Summary          string                  `json:"summary"`
	Rationale        string                  `json:"rationale"`
	ExpectedOutcome  string                  `json:"expectedOutcome"`
	AppliedEdits     []AppliedRefinementEdit `json:"appliedEdits"`
	HarnessStatePath string                  `json:"harnessStatePath"`
	RollbackOf       *string                 `json:"rollbackOf,omitempty"`
	Scope            *HarnessScope           `json:"scope,omitempty"`
	CreatedAt        string                  `json:"createdAt,omitempty"`
}

func EmptyHarnessState() HarnessState {
	e := map[RefinementKind]map[string]HarnessEntry{}
	for _, k := range REFINEMENT_KINDS {
		e[RefinementKind(k)] = map[string]HarnessEntry{}
	}
	return HarnessState{Schema: 1, Entries: e, Refinements: []HarnessRefinementEvent{}}
}
func GetGlobalHarnessStateDir(agentDir string) string {
	return filepath.Join(agentDir, HARNESS_STATE_DIR_NAME)
}
func GetLocalHarnessStateDir(artifactDir string) string {
	if artifactDir == "" {
		return ""
	}
	return filepath.Join(artifactDir, HARNESS_STATE_DIR_NAME)
}
func GetHarnessStatePath(dir string) string { return filepath.Join(dir, "harness_state.json") }
func FactoryEnabled(agentDir string) bool {
	b, e := os.ReadFile(filepath.Join(agentDir, FACTORY_SETTINGS_FILE_NAME))
	if e != nil {
		return false
	}
	var d map[string]any
	if json.Unmarshal(b, &d) != nil {
		return false
	}
	f, _ := d["factory"].(map[string]any)
	v, _ := f["enabled"].(bool)
	return v
}
func LoadHarnessState(dir string, scope HarnessScope) HarnessState {
	state := EmptyHarnessState()
	data, err := os.ReadFile(GetHarnessStatePath(dir))
	if err != nil {
		return state
	}
	var document map[string]json.RawMessage
	if json.Unmarshal(data, &document) != nil || document == nil {
		return state
	}
	if types.ValidateSerdeJSONNumbers(data) != nil {
		return state
	}
	if raw, ok := document["schema"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		var schema uint64
		if json.Unmarshal(raw, &schema) == nil {
			state.Schema = schema
		}
	}
	var entries map[RefinementKind]json.RawMessage
	if json.Unmarshal(document["entries"], &entries) == nil {
		for kind, records := range entries {
			if _, known := state.Entries[kind]; !known {
				continue
			}
			var rows map[string]json.RawMessage
			if json.Unmarshal(records, &rows) != nil {
				continue
			}
			for id, raw := range rows {
				var entry HarnessEntry
				if !harnessRequiredFields(raw, "id", "kind", "title", "content", "path", "reference", "arguments", "metadata", "source", "created_at", "updated_at", "version") || json.Unmarshal(raw, &entry) != nil {
					continue
				}
				if _, valid := state.Entries[entry.Kind]; !valid {
					continue
				}
				if entry.Scope != nil && *entry.Scope != HarnessScopeLocal && *entry.Scope != HarnessScopeGroup && *entry.Scope != HarnessScopeGlobal {
					continue
				}
				if entry.Scope == nil {
					entry.Scope = &scope
				}
				state.Entries[kind][id] = entry
			}
		}
	}
	var refinements []json.RawMessage
	if json.Unmarshal(document["refinements"], &refinements) == nil {
		for _, raw := range refinements {
			var event HarnessRefinementEvent
			var fields struct {
				Changes []json.RawMessage `json:"changes"`
			}
			if !harnessRequiredFields(raw, "id", "trigger", "changes", "evidence", "outcome", "created_at") || json.Unmarshal(raw, &event) != nil || json.Unmarshal(raw, &fields) != nil {
				continue
			}
			valid := true
			for _, change := range fields.Changes {
				if bytes.Equal(bytes.TrimSpace(change), []byte("null")) {
					valid = false
					break
				}
			}
			if valid {
				state.Refinements = append(state.Refinements, event)
			}
		}
	}
	return state
}

// harnessRequiredFields matches serde's rejection of missing or null required fields.
func harnessRequiredFields(raw json.RawMessage, fields ...string) bool {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return false
	}
	for _, field := range fields {
		value, ok := object[field]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return false
		}
	}
	return true
}

func SaveHarnessState(dir string, state HarnessState) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	normalized := state
	normalized.Entries = make(map[RefinementKind]map[string]HarnessEntry, len(state.Entries)+len(REFINEMENT_KINDS))
	for kind, rows := range state.Entries {
		if rows == nil {
			rows = map[string]HarnessEntry{}
		}
		copied := make(map[string]HarnessEntry, len(rows))
		for id, entry := range rows {
			if entry.Reference == nil {
				entry.Reference = map[string]any{}
			}
			if entry.Arguments == nil {
				entry.Arguments = map[string]any{}
			}
			if entry.Metadata == nil {
				entry.Metadata = map[string]any{}
			}
			copied[id] = entry
		}
		normalized.Entries[kind] = copied
	}
	for _, kind := range REFINEMENT_KINDS {
		if normalized.Entries[RefinementKind(kind)] == nil {
			normalized.Entries[RefinementKind(kind)] = map[string]HarnessEntry{}
		}
	}
	if normalized.Refinements == nil {
		normalized.Refinements = []HarnessRefinementEvent{}
	}
	for index := range normalized.Refinements {
		if normalized.Refinements[index].Changes == nil {
			normalized.Refinements[index].Changes = []string{}
		}
	}
	// Rust orders these keys by enum declaration, not by their JSON names.
	keys := append([]string(nil), REFINEMENT_KINDS...)
	var extra []string
	for kind := range normalized.Entries {
		if !slices.Contains(REFINEMENT_KINDS, string(kind)) {
			extra = append(extra, string(kind))
		}
	}
	sort.Strings(extra)
	entries := types.NewOrderedObject()
	for _, kind := range append(keys, extra...) {
		rows, err := json.Marshal(normalized.Entries[RefinementKind(kind)])
		if err != nil {
			return "", err
		}
		entries.Set(kind, rows)
	}
	document := struct {
		Schema      uint64                   `json:"schema"`
		Entries     types.OrderedObject      `json:"entries"`
		Refinements []HarnessRefinementEvent `json:"refinements"`
	}{normalized.Schema, entries, normalized.Refinements}
	path := resolvedStateFile(GetHarnessStatePath(dir))
	if err := writeHarnessStateFile(path, document); err != nil {
		return "", err
	}
	return path, nil
}
func MergeHarnessStates(global *HarnessState, group, local *HarnessState) HarnessState {
	out := EmptyHarnessState()
	states := []struct {
		s     *HarnessState
		scope HarnessScope
	}{{global, HarnessScopeGlobal}, {group, HarnessScopeGroup}, {local, HarnessScopeLocal}}
	for _, x := range states {
		if x.s == nil {
			continue
		}
		if x.s.Schema > out.Schema {
			out.Schema = x.s.Schema
		}
		for k, rows := range x.s.Entries {
			for id, row := range rows {
				scope := x.scope
				row.Scope = &scope
				if _, exists := out.Entries[k][id]; exists {
					id = string(scope) + ":" + id
				}
				out.Entries[k][id] = row
			}
		}
		out.Refinements = append(out.Refinements, x.s.Refinements...)
	}
	return out
}
func GetRefinementHistoryPath(dir string) string {
	return filepath.Join(dir, REFINEMENT_HISTORY_FILE_NAME)
}
func LoadGlobalRefinementHistory(dir string) []RefinementResult {
	data, err := os.ReadFile(GetRefinementHistoryPath(dir))
	if err != nil {
		return nil
	}
	var results []RefinementResult
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var result RefinementResult
		if json.Unmarshal([]byte(line), &result) == nil {
			if result.Scope == nil {
				scope := HarnessScopeGlobal
				result.Scope = &scope
			}
			results = append(results, result)
		}
	}
	return results
}
func AppendGlobalRefinement(dir string, result RefinementResult) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(GetRefinementHistoryPath(dir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := file.Chmod(0600); err != nil {
		return err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(file, string(encoded))
	return err
}
func MergeRefinementHistory(histories ...[]RefinementResult) []RefinementResult {
	byID := make(map[string]RefinementResult)
	for _, history := range histories {
		for _, result := range history {
			if existing, ok := byID[result.ID]; ok && result.Scope == nil && existing.Scope != nil {
				result.Scope = existing.Scope
			}
			byID[result.ID] = result
		}
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	merged := make([]RefinementResult, 0, len(ids))
	for _, id := range ids {
		merged = append(merged, byID[id])
	}
	return merged
}
func FormatRefinementNoticeBody(result RefinementResult) string {
	lines := []string{compactHarnessText(result.Summary, DEFAULT_OVERVIEW_CONTENT_LIMIT)}
	for _, edit := range result.AppliedEdits {
		if !edit.Applied {
			continue
		}
		entry := edit.After
		if entry == nil {
			entry = edit.Before
		}
		scope := HarnessScopeLocal
		if entry != nil && entry.Scope != nil {
			scope = *entry.Scope
		} else if result.Scope != nil {
			scope = *result.Scope
		}
		title, content := edit.ID, ""
		if entry != nil {
			title, content = entry.Title, entry.Content
		}
		lines = append(lines, fmt.Sprintf("- %s %s [%s:%s] %s: %s", edit.Action, edit.Kind, scope, edit.ID, title, compactHarnessText(content, DEFAULT_OVERVIEW_CONTENT_LIMIT)))
	}
	return strings.Join(lines, "\n")
}
func InferRefinementResultScope(result RefinementResult) *HarnessScope {
	if result.Scope != nil {
		scope := *result.Scope
		return &scope
	}
	scopes := make(map[HarnessScope]bool)
	for _, edit := range result.AppliedEdits {
		entry := edit.After
		if entry == nil {
			entry = edit.Before
		}
		if entry != nil && entry.Scope != nil {
			scopes[*entry.Scope] = true
		}
	}
	if len(scopes) != 1 {
		return nil
	}
	for scope := range scopes {
		value := scope
		return &value
	}
	return nil
}
func nowRefinementISO() string { return time.Now().UTC().Format(time.RFC3339Nano) }
