package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

// WorkflowMemory is the versioned memory row a workflow may return for replacement.
type WorkflowMemory struct {
	Scope   HarnessScope `json:"scope"`
	ID      string       `json:"id"`
	Version uint64       `json:"version"`
	Title   string       `json:"title"`
	Content string       `json:"content"`
	Path    string       `json:"path"`
}

func readHarnessDocument(path string) (map[string]json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read harness state at %s: %w", path, err)
	}
	if err := types.ValidateSerdeJSONNumbers(data); err != nil {
		return nil, fmt.Errorf("malformed harness state at %s: %w", path, err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(data, &document); err != nil || document == nil {
		if err == nil {
			err = errors.New("expected an object")
		}
		return nil, fmt.Errorf("malformed harness state at %s: %w", path, err)
	}
	if raw, ok := document["schema"]; ok {
		var schema uint64
		if err := json.Unmarshal(raw, &schema); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil, fmt.Errorf("malformed harness state at %s: invalid schema", path)
		}
	}
	if raw, ok := document["refinements"]; ok {
		var refinements []json.RawMessage
		if err := json.Unmarshal(raw, &refinements); err != nil || refinements == nil {
			return nil, fmt.Errorf("malformed harness state at %s: invalid refinements", path)
		}
	}
	return document, nil
}

func harnessEntriesObject(document map[string]json.RawMessage, path string) (map[string]json.RawMessage, error) {
	raw, ok := document["entries"]
	if !ok {
		return nil, fmt.Errorf("malformed harness state at %s: expected an entries object", path)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
		return nil, fmt.Errorf("malformed harness state at %s: expected an entries object", path)
	}
	return entries, nil
}

func decodeHarnessObject(raw json.RawMessage) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil || object == nil {
		if err == nil {
			err = errors.New("expected an object")
		}
		return nil, err
	}
	return object, nil
}

// ReadHarnessEntries validates and labels every known entry in a store.
func ReadHarnessEntries(dir string, scope HarnessScope) ([]map[string]any, error) {
	path := GetHarnessStatePath(dir)
	document, err := readHarnessDocument(path)
	if err != nil {
		return nil, err
	}
	if document == nil {
		return []map[string]any{}, nil
	}
	entries, err := harnessEntriesObject(document, path)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0)
	for _, kind := range REFINEMENT_KINDS {
		raw, ok := entries[kind]
		if !ok {
			continue
		}
		var records map[string]json.RawMessage
		if err := json.Unmarshal(raw, &records); err != nil || records == nil {
			return nil, fmt.Errorf("malformed harness state at %s: expected an object for %s entries", path, kind)
		}
		ids := make([]string, 0, len(records))
		for id := range records {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			entry, err := decodeHarnessObject(records[id])
			if err != nil {
				return nil, fmt.Errorf("malformed harness state at %s: invalid %s entry %s", path, kind, id)
			}
			entryKind, kindOK := entry["kind"].(string)
			entryID, idOK := entry["id"].(string)
			_, titleOK := entry["title"].(string)
			_, contentOK := entry["content"].(string)
			if !kindOK || entryKind != kind || !idOK || entryID != id || !titleOK || !contentOK {
				return nil, fmt.Errorf("malformed harness state at %s: invalid %s entry %s", path, kind, id)
			}
			entry["scope"] = string(scope)
			rows = append(rows, entry)
		}
	}
	return rows, nil
}

// ReadWorkflowMemories returns validated memories in stable ID order.
func ReadWorkflowMemories(dir string, scope HarnessScope) ([]WorkflowMemory, error) {
	entries, err := ReadHarnessEntries(dir, scope)
	if err != nil {
		return nil, err
	}
	memories := make([]WorkflowMemory, 0)
	for _, entry := range entries {
		if entry["kind"] != string(RefinementKindMemory) {
			continue
		}
		data, err := json.Marshal(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid workflow memory snapshot: %w", err)
		}
		var row HarnessEntry
		if err := json.Unmarshal(data, &row); err != nil {
			return nil, fmt.Errorf("invalid workflow memory snapshot: %w", err)
		}
		memories = append(memories, WorkflowMemory{Scope: scope, ID: row.ID, Version: row.Version, Title: row.Title, Content: row.Content, Path: row.Path})
	}
	return memories, nil
}

func resolvedStateFile(path string) string {
	current := path
	for range 40 {
		target, err := os.Readlink(current)
		if err != nil {
			return current
		}
		if filepath.IsAbs(target) {
			current = target
		} else {
			current = filepath.Join(filepath.Dir(current), target)
		}
	}
	return current
}

func writeHarnessStateFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return AtomicWrite(path, data)
}

func acquireHarnessStateLock(path string) (*LockDir, error) {
	var err error
	for attempt := range 50 {
		var lock *LockDir
		lock, err = AcquireLockDir(path, 10*time.Second)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, os.ErrExist) || attempt == 49 {
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil, err
}

func ensureHarnessStateLock(lock *LockDir) error {
	info, err := os.Stat(lock.path)
	if err != nil {
		return err
	}
	if !info.ModTime().Equal(lock.created) {
		return fmt.Errorf("harness state lock lost: %s", lock.path)
	}
	return nil
}

// rewriteWorkflowObject keeps existing field positions and appends new fields in update order.
func rewriteWorkflowObject(raw json.RawMessage, update func(*types.OrderedObject)) (json.RawMessage, error) {
	var object types.OrderedObject
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	update(&object)
	return object.MarshalJSON()
}

// ApplyWorkflowMemories replaces all memories after validating their scope, identity, and versions.
// An empty returned path means there was no state file to back up or no rewrite was needed.
func ApplyWorkflowMemories(dir string, scope HarnessScope, output any) (string, error) {
	data, err := json.Marshal(output)
	if err != nil {
		return "", fmt.Errorf("workflow memory output must be an array of memory records: %w", err)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return "", errors.New("workflow memory output must be an array of memory records")
	}
	var rawRewrites []json.RawMessage
	if err := json.Unmarshal(data, &rawRewrites); err != nil {
		return "", fmt.Errorf("workflow memory output must be an array of memory records: %w", err)
	}
	for _, raw := range rawRewrites {
		if !harnessRequiredFields(raw, "scope", "id", "version", "title", "content", "path") {
			return "", errors.New("workflow memory output must contain all required fields")
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var rewrites []WorkflowMemory
	if err := decoder.Decode(&rewrites); err != nil {
		return "", fmt.Errorf("workflow memory output must be an array of memory records: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return "", errors.New("workflow memory output must contain one JSON array")
	}
	statePath := resolvedStateFile(GetHarnessStatePath(dir))
	lock, err := acquireHarnessStateLock(statePath)
	if errors.Is(err, os.ErrNotExist) && len(rewrites) == 0 {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("cannot lock harness state at %s: %w", statePath, err)
	}
	defer lock.Close()
	document, err := readHarnessDocument(statePath)
	if err != nil {
		return "", err
	}
	if document == nil {
		return "", fmt.Errorf("harness state disappeared at %s", statePath)
	}
	entries, err := harnessEntriesObject(document, statePath)
	if err != nil {
		return "", err
	}
	memoryRaw, ok := entries[string(RefinementKindMemory)]
	if !ok {
		return "", errors.New("malformed harness state: missing memory entries")
	}
	var records map[string]json.RawMessage
	if err := json.Unmarshal(memoryRaw, &records); err != nil || records == nil {
		return "", errors.New("malformed harness state: memory entries must be an object")
	}
	if len(rewrites) != len(records) {
		return "", errors.New("workflow memory output must contain every selected memory exactly once")
	}
	seen := make(map[string]bool, len(rewrites))
	for _, rewrite := range rewrites {
		if rewrite.Scope != scope || seen[rewrite.ID] {
			return "", errors.New("workflow memory output contains a duplicate or wrong-scope record")
		}
		seen[rewrite.ID] = true
		if strings.TrimSpace(rewrite.Title) == "" || strings.TrimSpace(rewrite.Content) == "" || strings.TrimSpace(rewrite.Path) == "" {
			return "", errors.New("workflow memory title, content, and path cannot be blank")
		}
		raw, ok := records[rewrite.ID]
		if !ok {
			return "", fmt.Errorf("workflow memory %q no longer exists", rewrite.ID)
		}
		current, err := decodeHarnessObject(raw)
		if err != nil {
			return "", fmt.Errorf("workflow memory %q no longer exists", rewrite.ID)
		}
		version, versionOK := current["version"].(json.Number)
		parsedVersion, versionErr := strconv.ParseUint(version.String(), 10, 64)
		storedID, idOK := current["id"].(string)
		storedKind, kindOK := current["kind"].(string)
		storedScope, hasScope := current["scope"].(string)
		if !versionOK || versionErr != nil || parsedVersion != rewrite.Version || !idOK || storedID != rewrite.ID || !kindOK || storedKind != string(RefinementKindMemory) || hasScope && storedScope != string(scope) {
			return "", fmt.Errorf("workflow memory %q changed while the workflow was running", rewrite.ID)
		}
	}
	if len(rewrites) == 0 {
		return "", nil
	}
	backup := fmt.Sprintf("%s.pre-workflow-%d-%d.json", strings.TrimSuffix(statePath, filepath.Ext(statePath)), time.Now().UnixNano(), os.Getpid())
	original, err := os.ReadFile(statePath)
	if err != nil {
		return "", fmt.Errorf("cannot back up harness state to %s: %w", backup, err)
	}
	if _, err := types.NormalizeSerdeJSONValue(bytes.TrimSpace(original)); err != nil {
		return "", fmt.Errorf("malformed harness state at %s: %w", statePath, err)
	}
	if err := os.WriteFile(backup, original, 0600); err != nil {
		return "", fmt.Errorf("cannot back up harness state to %s: %w", backup, err)
	}
	updatedRecords := make(map[string]json.RawMessage, len(rewrites))
	for _, rewrite := range rewrites {
		title, _ := json.Marshal(rewrite.Title)
		content, _ := json.Marshal(rewrite.Content)
		path, _ := json.Marshal(rewrite.Path)
		version := rewrite.Version
		if version != ^uint64(0) {
			version++
		}
		updated, err := rewriteWorkflowObject(records[rewrite.ID], func(object *types.OrderedObject) {
			object.Set("title", title)
			object.Set("content", content)
			object.Set("path", path)
			object.Set("version", json.RawMessage(strconv.FormatUint(version, 10)))
		})
		if err != nil {
			return "", err
		}
		updatedRecords[rewrite.ID] = updated
	}
	memory, err := rewriteWorkflowObject(memoryRaw, func(object *types.OrderedObject) {
		for _, rewrite := range rewrites {
			object.Set(rewrite.ID, updatedRecords[rewrite.ID])
		}
	})
	if err != nil {
		return "", err
	}
	updatedEntries, err := rewriteWorkflowObject(document["entries"], func(object *types.OrderedObject) { object.Set("memory", memory) })
	if err != nil {
		return "", err
	}
	updatedDocument, err := rewriteWorkflowObject(original, func(object *types.OrderedObject) { object.Set("entries", updatedEntries) })
	if err != nil {
		return "", err
	}
	updatedDocument, err = types.NormalizeSerdeJSONValue(updatedDocument)
	if err != nil {
		return "", err
	}
	if err := ensureHarnessStateLock(lock); err != nil {
		return "", err
	}
	if err := writeHarnessStateFile(statePath, updatedDocument); err != nil {
		return "", err
	}
	return backup, nil
}

// DeleteHarnessEntryFromStore removes the unchanged snapshot from its original store.
func DeleteHarnessEntryFromStore(dir string, snapshot any) error {
	data, err := json.Marshal(snapshot)
	if err != nil {
		return errors.New("invalid harness entry snapshot")
	}
	snapshotMap, err := decodeHarnessObject(data)
	if err != nil {
		return errors.New("invalid harness entry snapshot")
	}
	kind, ok := snapshotMap["kind"].(string)
	if !ok {
		return errors.New("invalid harness entry kind")
	}
	validKind := false
	for _, knownKind := range REFINEMENT_KINDS {
		if kind == knownKind {
			validKind = true
			break
		}
	}
	if !validKind {
		return errors.New("invalid harness entry kind")
	}
	id, ok := snapshotMap["id"].(string)
	if !ok {
		return errors.New("invalid harness entry ID")
	}
	stale := fmt.Errorf("harness entry %s:%s changed or was removed; reopen /harness", kind, id)
	path := resolvedStateFile(GetHarnessStatePath(dir))
	lock, err := acquireHarnessStateLock(path)
	if err != nil {
		return fmt.Errorf("%w: %v", stale, err)
	}
	defer lock.Close()
	document, err := readHarnessDocument(path)
	if err != nil {
		return err
	}
	if document == nil {
		return stale
	}
	entries, err := harnessEntriesObject(document, path)
	if err != nil {
		return err
	}
	kindRaw, ok := entries[kind]
	if !ok {
		return stale
	}
	var records map[string]json.RawMessage
	if err := json.Unmarshal(kindRaw, &records); err != nil || records == nil {
		return fmt.Errorf("malformed harness state at %s: expected an object for %s entries", path, kind)
	}
	currentRaw, ok := records[id]
	if !ok {
		return stale
	}
	current, err := decodeHarnessObject(currentRaw)
	if err != nil {
		return fmt.Errorf("malformed harness state at %s: invalid %s entry %s", path, kind, id)
	}
	for key, value := range current {
		if key == "scope" {
			continue
		}
		if snapshotValue, ok := snapshotMap[key]; !ok || !reflect.DeepEqual(value, snapshotValue) {
			return stale
		}
	}
	for key := range snapshotMap {
		if key != "scope" {
			if _, ok := current[key]; !ok {
				return stale
			}
		}
	}
	updatedKind, err := rewriteWorkflowObject(kindRaw, func(object *types.OrderedObject) { delete(object.Values, id) })
	if err != nil {
		return err
	}
	updatedEntries, err := rewriteWorkflowObject(document["entries"], func(object *types.OrderedObject) { object.Set(kind, updatedKind) })
	if err != nil {
		return err
	}
	original, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	updatedDocument, err := rewriteWorkflowObject(original, func(object *types.OrderedObject) { object.Set("entries", updatedEntries) })
	if err != nil {
		return err
	}
	updatedDocument, err = types.NormalizeSerdeJSONValue(updatedDocument)
	if err != nil {
		return err
	}
	if err := ensureHarnessStateLock(lock); err != nil {
		return err
	}
	return writeHarnessStateFile(path, updatedDocument)
}

// UpdateHarnessState performs a locked read-modify-write and returns the callback result.
func UpdateHarnessState[R any](dir string, scope HarnessScope, update func(*HarnessState) R) (R, string, error) {
	return TryUpdateHarnessState(dir, scope, func(state *HarnessState) (R, error) { return update(state), nil })
}

// TryUpdateHarnessState leaves the persisted document untouched when update returns an error.
func TryUpdateHarnessState[R any](dir string, scope HarnessScope, update func(*HarnessState) (R, error)) (R, string, error) {
	var zero R
	if err := os.MkdirAll(dir, 0700); err != nil {
		return zero, "", err
	}
	path := resolvedStateFile(GetHarnessStatePath(dir))
	lock, err := acquireHarnessStateLock(path)
	if err != nil {
		return zero, "", err
	}
	defer lock.Close()
	state := LoadHarnessState(dir, scope)
	result, err := update(&state)
	if err != nil {
		return zero, "", err
	}
	if err := ensureHarnessStateLock(lock); err != nil {
		return zero, "", err
	}
	written, err := SaveHarnessState(dir, state)
	if err != nil {
		return zero, "", err
	}
	return result, written, nil
}
