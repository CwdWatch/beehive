package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/db"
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
func GetHarnessStatePath(dir string) string {
	home, scope, err := harnessAddress(dir, harnessDirScope(dir))
	if err != nil {
		return ""
	}
	return filepath.Join(home, db.FileName) + "#" + scope
}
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

// ReadHarnessState reads a harness scope from its database.
func ReadHarnessState(dir string, scope HarnessScope) (HarnessState, error) {
	d, key, err := harnessStore(dir, scope)
	if err != nil {
		return EmptyHarnessState(), err
	}
	return readHarnessDB(context.Background(), d, key, scope)
}

func LoadHarnessState(dir string, scope HarnessScope) HarnessState {
	state, err := ReadHarnessState(dir, scope)
	if err != nil {
		log.Printf("cannot read harness state %s (%s): %v", dir, scope, err)
		return EmptyHarnessState()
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
	scope := harnessDirScope(dir)
	d, key, err := harnessStore(dir, scope)
	if err != nil {
		return "", err
	}
	ctx := context.Background()
	err = d.Tx(ctx, func(tx *sql.Tx) error {
		before, err := readHarnessDB(ctx, tx, key, scope)
		if err != nil {
			return err
		}
		return writeHarnessDiff(ctx, tx, key, before, state)
	})
	return GetHarnessStatePath(dir), err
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
