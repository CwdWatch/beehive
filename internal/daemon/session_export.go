package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
)

// export_html renders the supplied session snapshot to the standalone viewer.
func export_html(data core.SessionExportData, sessionFile string, outputPath *string) (string, error) {
	return core.ExportSessionToHTML(data, sessionFile, outputPath)
}

// export_html_impl snapshots a persisted session for HTML export.
func export_html_impl(store *SessionFile, systemPrompt *string, tools []json.RawMessage, outputPath *string) (string, error) {
	if store == nil {
		return "", fmt.Errorf("Session is still initializing")
	}
	header, err := json.Marshal(store.Header)
	if err != nil {
		return "", err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(header, &fields); err != nil {
		return "", err
	}
	fields["type"] = json.RawMessage(`"session"`)
	header, err = json.Marshal(fields)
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
	return export_html(core.SessionExportData{Header: header, Entries: entries, LeafID: leaf, SystemPrompt: systemPrompt, Tools: tools}, store.Path, outputPath)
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
		raw, err := json.Marshal(entry)
		if err != nil {
			return "", err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return "", err
		}
		fields["parentId"], _ = json.Marshal(previous)
		raw, err = json.Marshal(fields)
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

// export_jsonl_impl is the synchronous preparation and write operation.
func export_jsonl_impl(store *SessionFile, cwd string, outputPath *string) (string, error) {
	return export_jsonl(store, cwd, outputPath)
}

// render_call has no custom renderer in the Rust tool surface.
func render_call(registered bool, toolCallID, toolName string, args json.RawMessage) *string {
	_ = toolCallID
	_ = args
	if !registered || toolName == "" {
		return nil
	}
	return nil
}

// render_result has no custom renderer in the Rust tool surface.
func render_result(registered bool, toolCallID, toolName string, result []json.RawMessage, details json.RawMessage, isError bool) any {
	_ = registered
	_ = toolCallID
	_ = toolName
	_ = result
	_ = details
	_ = isError
	return nil
}
