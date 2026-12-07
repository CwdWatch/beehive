package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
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

// encodeExportRow re-chains a copy of the row without changing its on-disk field order.
func encodeExportRow(entry SessionStoreEntry, parent *string) ([]byte, error) {
	entry.ParentID = parent
	return marshalSessionLine(entry)
}

type jsonlExportSnapshot struct {
	id         string
	windowPath *string
	leaf       *string
	body       []byte
}

// snapshotJSONLExport captures the branch or stream cursor while the live store is locked.
func snapshotJSONLExport(store *SessionFile) (jsonlExportSnapshot, error) {
	if store == nil {
		return jsonlExportSnapshot{}, fmt.Errorf("Session is still initializing")
	}
	snapshot := jsonlExportSnapshot{id: store.SessionID()}
	if _, windowed := store.windowView(); windowed {
		path := store.Path
		snapshot.windowPath = &path
		snapshot.leaf = optionalString(store.LeafID)
		return snapshot, nil
	}
	var previous *string
	for _, entry := range store.Branch() {
		raw, err := encodeExportRow(entry, previous)
		if err != nil {
			return jsonlExportSnapshot{}, err
		}
		snapshot.body = append(append(snapshot.body, raw...), '\n')
		id := entry.ID
		previous = &id
	}
	return snapshot, nil
}

// writeJSONLExport writes the captured branch without holding the live store lock.
func writeJSONLExport(snapshot jsonlExportSnapshot, cwd string, outputPath *string) (string, error) {
	dir := cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	var target string
	if outputPath != nil {
		target = *outputPath
		if !filepath.IsAbs(target) {
			target = filepath.Join(dir, target)
		}
	} else {
		target = filepath.Join(dir, "session-"+strings.NewReplacer(":", "-", ".", "-").Replace(core.FormatISONow())+".jsonl")
	}
	if parent := filepath.Dir(target); parent != "." {
		if err := os.MkdirAll(parent, 0755); err != nil {
			return "", fmt.Errorf("creating %s: %w", parent, err)
		}
	}
	header, err := marshalSessionLine(struct {
		Type      string `json:"type"`
		Version   uint32 `json:"version"`
		ID        string `json:"id"`
		Timestamp string `json:"timestamp"`
		CWD       string `json:"cwd"`
	}{Type: "session", Version: core.CurrentSessionVersion, ID: snapshot.id, Timestamp: core.FormatISONow(), CWD: cwd})
	if err != nil {
		return "", err
	}
	if snapshot.windowPath != nil {
		if err := StreamBranchExport(*snapshot.windowPath, snapshot.leaf, header, target); err != nil {
			return "", err
		}
		return target, nil
	}
	data := append(append(header, '\n'), snapshot.body...)
	if err := os.WriteFile(target, data, 0600); err != nil {
		return "", err
	}
	return target, nil
}
