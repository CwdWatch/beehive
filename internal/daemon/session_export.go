package daemon

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
)

// exportHTMLSnapshot snapshots a persisted session for HTML export.
func exportHTMLSnapshot(store *SessionFile, systemPrompt *string, tools []json.RawMessage, rendered any, outputPath *string) (string, error) {
	header, err := json.Marshal(store.Header)
	if err != nil {
		return "", err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(header, &fields); err != nil {
		return "", err
	}
	fields["type"] = json.RawMessage(`"session"`)
	ordered := types.NewOrderedObject()
	ordered.Set("type", fields["type"])
	var keys []string
	dec := json.NewDecoder(strings.NewReader(string(header)))
	_, _ = dec.Token()
	for dec.More() {
		tok, _ := dec.Token()
		key, _ := tok.(string)
		var skip json.RawMessage
		_ = dec.Decode(&skip)
		keys = append(keys, key)
	}
	for _, key := range keys {
		if key != "type" {
			ordered.Set(key, fields[key])
		}
	}
	header, err = json.Marshal(ordered)
	if err != nil {
		return "", err
	}
	entries := make([]json.RawMessage, 0, len(store.Entries))
	for _, entry := range store.Entries {
		raw, err := json.Marshal(entry)
		if err != nil {
			return "", fmt.Errorf("serializing session entries: %w", err)
		}
		entries = append(entries, raw)
	}
	var leaf *string
	if store.LeafID != "" {
		leaf = &store.LeafID
	}
	return core.ExportSessionToHTML(core.SessionExportData{Header: header, Entries: entries, LeafID: leaf, SystemPrompt: systemPrompt, Tools: tools, RenderedTools: rendered}, store.Path, outputPath)
}

// encodeExportRow re-chains an exported row and writes an explicit null parent for the root.
func encodeExportRow(entry SessionStoreEntry, parent *string) ([]byte, error) {
	raw, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	fields["parentId"], _ = json.Marshal(parent)
	return json.Marshal(fields)
}

// export_jsonl writes the active branch as a standalone, linear session file.
func export_jsonl(store *SessionFile, cwd string, outputPath *string) (string, error) {
	if store == nil {
		return "", fmt.Errorf("Session is still initializing")
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	var target string
	if outputPath != nil {
		target = *outputPath
		if !filepath.IsAbs(target) {
			target = filepath.Join(cwd, target)
		}
	} else {
		target = filepath.Join(cwd, "session-"+strings.NewReplacer(":", "-", ".", "-").Replace(core.FormatISONow())+".jsonl")
	}
	if parent := filepath.Dir(target); parent != "." {
		if err := os.MkdirAll(parent, 0755); err != nil {
			return "", fmt.Errorf("creating %s: %w", parent, err)
		}
	}
	header, err := json.Marshal(map[string]any{"type": "session", "version": core.CurrentSessionVersion, "id": store.SessionID(), "timestamp": core.FormatISONow(), "cwd": cwd})
	if err != nil {
		return "", err
	}
	if _, windowed := store.windowView(); windowed {
		var leaf *string
		if store.LeafID != "" {
			leaf = &store.LeafID
		}
		if err := StreamBranchExport(store.Path, leaf, header, target); err != nil {
			return "", err
		}
		return target, nil
	}
	entries := store.Branch()
	rows := make([]json.RawMessage, 0, len(entries))
	var previous *string
	for _, entry := range entries {
		raw, err := encodeExportRow(entry, previous)
		if err != nil {
			return "", err
		}
		rows = append(rows, raw)
		id := entry.ID
		previous = &id
	}
	data := append(append([]byte(nil), header...), '\n')
	for _, row := range rows {
		data = append(append(data, row...), '\n')
	}
	if err := os.WriteFile(target, data, 0600); err != nil {
		return "", err
	}
	return target, nil
}
