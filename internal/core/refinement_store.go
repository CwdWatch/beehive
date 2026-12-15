package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

type WorkflowMemory struct {
	Scope   HarnessScope `json:"scope"`
	ID      string       `json:"id"`
	Version uint64       `json:"version"`
	Title   string       `json:"title"`
	Content string       `json:"content"`
	Path    string       `json:"path"`
}

func decodeHarnessObject(raw json.RawMessage) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var obj map[string]any
	if err := decoder.Decode(&obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, errors.New("expected an object")
	}
	return obj, nil
}

func ReadHarnessEntries(dir string, scope HarnessScope) ([]map[string]any, error) {
	d, key, err := harnessStore(dir, scope)
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT kind,id,payload FROM harness_entries WHERE scope=? AND kind IN ('prompt','memory','skill','subagent','factory') ORDER BY CASE kind WHEN 'prompt' THEN 0 WHEN 'memory' THEN 1 WHEN 'skill' THEN 2 WHEN 'subagent' THEN 3 ELSE 4 END,id`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var kind, id, payload string
		if err := rows.Scan(&kind, &id, &payload); err != nil {
			return nil, err
		}
		entry, err := decodeHarnessObject(json.RawMessage(payload))
		if err != nil {
			return nil, err
		}
		if entry["kind"] != kind || entry["id"] != id {
			return nil, fmt.Errorf("invalid harness entry %s:%s", kind, id)
		}
		if _, ok := entry["title"].(string); !ok {
			return nil, fmt.Errorf("invalid harness entry %s:%s", kind, id)
		}
		if _, ok := entry["content"].(string); !ok {
			return nil, fmt.Errorf("invalid harness entry %s:%s", kind, id)
		}
		entry["scope"] = string(scope)
		result = append(result, entry)
	}
	return result, rows.Err()
}

func ReadWorkflowMemories(dir string, scope HarnessScope) ([]WorkflowMemory, error) {
	entries, err := ReadHarnessEntries(dir, scope)
	if err != nil {
		return nil, err
	}
	result := []WorkflowMemory{}
	for _, entry := range entries {
		if entry["kind"] != "memory" {
			continue
		}
		b, err := json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		var row HarnessEntry
		if err = json.Unmarshal(b, &row); err != nil {
			return nil, err
		}
		result = append(result, WorkflowMemory{Scope: scope, ID: row.ID, Version: row.Version, Title: row.Title, Content: row.Content, Path: row.Path})
	}
	return result, nil
}

func resolvedStateFile(path string) string { return filepath.Clean(path) }

func ApplyWorkflowMemories(dir string, scope HarnessScope, output any) (string, error) {
	data, err := json.Marshal(output)
	if err != nil {
		return "", err
	}
	if len(bytes.TrimSpace(data)) == 0 || bytes.TrimSpace(data)[0] != '[' {
		return "", errors.New("workflow memory output must be an array")
	}
	var raw []json.RawMessage
	if err = json.Unmarshal(data, &raw); err != nil {
		return "", err
	}
	for _, item := range raw {
		if !harnessRequiredFields(item, "scope", "id", "version", "title", "content", "path") {
			return "", errors.New("workflow memory output must contain all required fields")
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var rewrites []WorkflowMemory
	if err = dec.Decode(&rewrites); err != nil {
		return "", err
	}
	var trailing any
	if err = dec.Decode(&trailing); err != io.EOF {
		return "", errors.New("workflow memory output must contain one JSON array")
	}
	d, key, err := harnessStore(dir, scope)
	if err != nil {
		return "", err
	}
	ctx := context.Background()
	err = d.Tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id,payload FROM harness_entries WHERE scope=? AND kind='memory'`, key)
		if err != nil {
			return err
		}
		records := map[string]map[string]any{}
		for rows.Next() {
			var id, payload string
			if err = rows.Scan(&id, &payload); err != nil {
				rows.Close()
				return err
			}
			obj, e := decodeHarnessObject(json.RawMessage(payload))
			if e != nil {
				rows.Close()
				return e
			}
			records[id] = obj
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(rewrites) != len(records) {
			return errors.New("workflow memory output must contain every selected memory exactly once")
		}
		seen := map[string]bool{}
		for _, r := range rewrites {
			if r.Scope != scope || seen[r.ID] {
				return errors.New("workflow memory output contains a duplicate or wrong-scope record")
			}
			seen[r.ID] = true
			if strings.TrimSpace(r.Title) == "" || strings.TrimSpace(r.Content) == "" || strings.TrimSpace(r.Path) == "" {
				return errors.New("workflow memory title, content, and path cannot be blank")
			}
			obj, ok := records[r.ID]
			if !ok {
				return fmt.Errorf("workflow memory %q no longer exists", r.ID)
			}
			version, ok := obj["version"].(json.Number)
			v, e := strconv.ParseUint(version.String(), 10, 64)
			if !ok || e != nil || v != r.Version || obj["id"] != r.ID || obj["kind"] != "memory" {
				return fmt.Errorf("workflow memory %q changed while the workflow was running", r.ID)
			}
			if stored, ok := obj["scope"].(string); ok && stored != string(scope) {
				return fmt.Errorf("workflow memory %q changed while the workflow was running", r.ID)
			}
		}
		for _, r := range rewrites {
			obj := records[r.ID]
			obj["title"] = r.Title
			obj["content"] = r.Content
			obj["path"] = r.Path
			if r.Version != ^uint64(0) {
				obj["version"] = r.Version + 1
			}
			b, e := json.Marshal(obj)
			if e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, `UPDATE harness_entries SET payload=? WHERE scope=? AND kind='memory' AND id=?`, string(b), key, r.ID); e != nil {
				return e
			}
		}
		return nil
	})
	return "", err
}

// SaveGlobalPrompt creates a prompt note or edits the specified version in the global store.
func SaveGlobalPrompt(dir, id string, version *uint64, title, content string) (HarnessEntry, error) {
	title = strings.TrimSpace(title)
	if title == "" || strings.TrimSpace(content) == "" {
		return HarnessEntry{}, errors.New("prompt title and content cannot be blank")
	}
	if (id == "") != (version == nil) {
		return HarnessEntry{}, errors.New("editing a prompt requires both id and version")
	}
	if id == "base_system_prompt" {
		return HarnessEntry{}, errors.New("base system prompt is not editable")
	}
	scope := HarnessScopeGlobal
	saved, _, err := TryUpdateHarnessState(dir, scope, func(state *HarnessState) (HarnessEntry, error) {
		prompts := state.Entries[RefinementKindPrompt]
		now := nowRefinementISO()
		entry, found := prompts[id]
		if version == nil {
			entry = HarnessEntry{
				ID: uuid.NewString(), Kind: RefinementKindPrompt, Scope: &scope,
				Path: "policy", CreatedAt: now,
				Reference: map[string]any{}, Arguments: map[string]any{}, Metadata: map[string]any{},
			}
		} else if !found || entry.ID != id || entry.Kind != RefinementKindPrompt || *entry.Scope != scope || entry.Version != *version {
			return HarnessEntry{}, errors.New("prompt changed or was removed; reload before editing")
		}
		entry.Title = title
		entry.Content = content
		entry.Source = "user"
		entry.UpdatedAt = now
		entry.Version++
		prompts[entry.ID] = entry
		return entry, nil
	})
	return saved, err
}

func DeleteHarnessEntryFromStore(dir string, snapshot any) error {
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	obj, err := decodeHarnessObject(data)
	if err != nil {
		return err
	}
	kind, ok := obj["kind"].(string)
	if !ok {
		return errors.New("invalid harness entry kind")
	}
	id, ok := obj["id"].(string)
	if !ok {
		return errors.New("invalid harness entry ID")
	}
	scope := harnessDirScope(dir)
	d, key, err := harnessStore(dir, scope)
	if err != nil {
		return err
	}
	ctx := context.Background()
	stale := fmt.Errorf("harness entry %s:%s changed or was removed; reopen /harness", kind, id)
	return d.Tx(ctx, func(tx *sql.Tx) error {
		var payload string
		if err := tx.QueryRowContext(ctx, `SELECT payload FROM harness_entries WHERE scope=? AND kind=? AND id=?`, key, kind, id).Scan(&payload); errors.Is(err, sql.ErrNoRows) {
			return stale
		} else if err != nil {
			return err
		}
		current, err := decodeHarnessObject(json.RawMessage(payload))
		if err != nil {
			return err
		}
		delete(current, "scope")
		delete(obj, "scope")
		if !reflect.DeepEqual(current, obj) {
			return stale
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM harness_entries WHERE scope=? AND kind=? AND id=?`, key, kind, id)
		return err
	})
}

func UpdateHarnessState[R any](dir string, scope HarnessScope, update func(*HarnessState) R) (R, string, error) {
	return TryUpdateHarnessState(dir, scope, func(state *HarnessState) (R, error) { return update(state), nil })
}
func TryUpdateHarnessState[R any](dir string, scope HarnessScope, update func(*HarnessState) (R, error)) (R, string, error) {
	var zero R
	d, key, err := harnessStore(dir, scope)
	if err != nil {
		return zero, "", err
	}
	ctx := context.Background()
	var result R
	err = d.Tx(ctx, func(tx *sql.Tx) error {
		before, err := readHarnessDB(ctx, tx, key, scope)
		if err != nil {
			return err
		}
		b, err := json.Marshal(before)
		if err != nil {
			return err
		}
		var state HarnessState
		if err = json.Unmarshal(b, &state); err != nil {
			return err
		}
		result, err = update(&state)
		if err != nil {
			return err
		}
		return writeHarnessDiff(ctx, tx, key, before, state)
	})
	if err != nil {
		return zero, "", err
	}
	return result, GetHarnessStatePath(dir), nil
}
