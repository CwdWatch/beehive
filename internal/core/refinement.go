package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	HARNESS_STATE_DIR_NAME       = "harness"
	REFINEMENT_HISTORY_FILE_NAME = "refinement_history.jsonl"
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
	ID              string                  `json:"id"`
	Summary         string                  `json:"summary"`
	Rationale       string                  `json:"rationale"`
	ExpectedOutcome string                  `json:"expectedOutcome"`
	AppliedEdits    []AppliedRefinementEdit `json:"appliedEdits"`
	RollbackOf      *string                 `json:"rollbackOf,omitempty"`
	Scope           *HarnessScope           `json:"scope,omitempty"`
	CreatedAt       string                  `json:"createdAt"`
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
	b, e := os.ReadFile(filepath.Join(agentDir, "settings.json"))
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
	s := EmptyHarnessState()
	b, e := os.ReadFile(GetHarnessStatePath(dir))
	if e != nil {
		return s
	}
	var raw struct {
		Schema      uint64                                        `json:"schema"`
		Entries     map[RefinementKind]map[string]json.RawMessage `json:"entries"`
		Refinements []HarnessRefinementEvent                      `json:"refinements"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return s
	}
	if raw.Schema > 0 {
		s.Schema = raw.Schema
	}
	for k, rows := range raw.Entries {
		for id, b := range rows {
			var row HarnessEntry
			if json.Unmarshal(b, &row) == nil {
				if row.Scope == nil {
					q := scope
					row.Scope = &q
				}
				s.Entries[k][id] = row
			}
		}
	}
	s.Refinements = raw.Refinements
	return s
}
func SaveHarnessState(dir string, s HarnessState) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	b, e := json.Marshal(s)
	if e != nil {
		return "", e
	}
	p := GetHarnessStatePath(dir)
	tmp := p + ".tmp"
	if e = os.WriteFile(tmp, b, 0600); e != nil {
		return "", e
	}
	if e = os.Rename(tmp, p); e != nil {
		return "", e
	}
	return p, nil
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
	f, e := os.Open(GetRefinementHistoryPath(dir))
	if e != nil {
		return nil
	}
	defer f.Close()
	var out []RefinementResult
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r RefinementResult
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			out = append(out, r)
		}
	}
	return out
}
func AppendGlobalRefinement(dir string, r RefinementResult) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, e := os.OpenFile(GetRefinementHistoryPath(dir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	b, e := json.Marshal(r)
	if e != nil {
		return e
	}
	_, e = fmt.Fprintln(f, string(b))
	return e
}
func MergeRefinementHistory(histories ...[]RefinementResult) []RefinementResult {
	var out []RefinementResult
	seen := map[string]bool{}
	for _, h := range histories {
		for _, r := range h {
			if !seen[r.ID] {
				out = append(out, r)
				seen[r.ID] = true
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}
func FormatRefinementNoticeBody(r RefinementResult) string {
	return fmt.Sprintf("Refinement %s: %s", r.ID, r.Summary)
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
