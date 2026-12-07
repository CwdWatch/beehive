package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

const treeStringLimit = 512

type sessionRowLinks struct {
	ID       string  `json:"id"`
	ParentID *string `json:"parentId"`
	Type     string  `json:"type"`
}

func (row *sessionRowLinks) UnmarshalJSON(data []byte) error {
	var links struct {
		ID       *string `json:"id"`
		ParentID *string `json:"parentId"`
		Type     *string `json:"type"`
	}
	if err := json.Unmarshal(data, &links); err != nil {
		return err
	}
	if links.ID == nil || links.Type == nil {
		return fmt.Errorf("session row missing id or type")
	}
	row.ID, row.ParentID, row.Type = *links.ID, links.ParentID, *links.Type
	return nil
}

func forEachSessionRow[T any](path string, visit func(T) error) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("read session file %s: %w", path, err)
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 64*1024), 64*1024*1024)
	headerSkipped := false
	for scan.Scan() {
		if !headerSkipped {
			if strings.TrimSpace(scan.Text()) != "" {
				headerSkipped = true
			}
			continue
		}
		line := strings.TrimSpace(scan.Text())
		if line == "" {
			continue
		}
		var row T
		if json.Unmarshal([]byte(line), &row) == nil {
			if err := visit(row); err != nil {
				return err
			}
		}
	}
	if err := scan.Err(); err != nil {
		return fmt.Errorf("read session file %s: %w", path, err)
	}
	return nil
}

func boundedTreeText(s string) string {
	if len(s) <= treeStringLimit {
		return s
	}
	end := treeStringLimit
	for end > 0 && !utf8.ValidString(s[:end]) {
		end--
	}
	return s[:end] + "…"
}

func leanTreeValue(v any) any {
	switch x := v.(type) {
	case string:
		return boundedTreeText(x)
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			block := map[string]any{}
			for _, k := range []string{"type", "text", "name"} {
				if value, ok := m[k]; ok {
					if text, ok := value.(string); ok {
						value = boundedTreeText(text)
					}
					block[k] = value
				}
			}
			out = append(out, block)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, value := range x {
			if k == "message" {
				out[k] = leanTreeValue(value)
				continue
			}
			switch value.(type) {
			case string, bool, json.Number, nil:
				if text, ok := value.(string); ok {
					value = boundedTreeText(text)
				}
				out[k] = value
			case []any:
				if k == "content" {
					out[k] = leanTreeValue(value)
				}
			}
		}
		return out
	default:
		return nil
	}
}

// StreamFlatTree scans a transcript and returns its compact preview rows.
func StreamFlatTree(path string) ([]json.RawMessage, error) {
	entries := []json.RawMessage{}
	labels := NewLabelState(nil)
	err := forEachSessionRow[SessionStoreEntry](path, func(e SessionStoreEntry) error {
		labels.Record(e)
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		var obj map[string]any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err = decoder.Decode(&obj); err != nil {
			return err
		}
		lean, _ := json.Marshal(leanTreeValue(obj))
		entries = append(entries, lean)
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		var obj map[string]json.RawMessage
		_ = json.Unmarshal(entry, &obj)
		var id string
		_ = json.Unmarshal(obj["id"], &id)
		node := map[string]json.RawMessage{"entry": entry}
		if label, ok := labels.Labels[id]; ok {
			node["label"], _ = json.Marshal(label)
			node["labelTimestamp"], _ = json.Marshal(labels.Timestamps[id])
		}
		b, err := json.Marshal(node)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// StreamUserMessages returns nonempty user text rows from a transcript.
func StreamUserMessages(path string) ([]json.RawMessage, error) {
	out := []json.RawMessage{}
	err := forEachSessionRow[SessionStoreEntry](path, func(e SessionStoreEntry) error {
		text, ok := UserEntryText(e)
		if ok && text != "" {
			b, err := json.Marshal(map[string]string{"entryId": e.ID, "text": text})
			if err != nil {
				return err
			}
			out = append(out, b)
		}
		return nil
	})
	return out, err
}

func sessionPathIDs(parents map[string]*string, leaf string) map[string]bool {
	ids := map[string]bool{}
	for leaf != "" && !ids[leaf] {
		p, ok := parents[leaf]
		if !ok {
			break
		}
		ids[leaf] = true
		if p == nil {
			break
		}
		leaf = *p
	}
	return ids
}

// openPathTo reads only the selected ancestry and labels into a temporary fork source.
func (s *SessionFile) openPathTo(target string) (*SessionFile, error) {
	parents := make(map[string]*string)
	var labels []string
	err := forEachSessionRow[sessionRowLinks](s.Path, func(row sessionRowLinks) error {
		parents[row.ID] = row.ParentID
		if row.Type == "label" {
			labels = append(labels, row.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	wanted := sessionPathIDs(parents, target)
	if len(wanted) == 0 {
		return nil, nil
	}
	for _, id := range labels {
		wanted[id] = true
	}
	path := &SessionFile{Path: s.Path, Header: s.Header, byID: make(map[string]int, len(wanted))}
	err = forEachSessionRow[SessionStoreEntry](s.Path, func(entry SessionStoreEntry) error {
		if wanted[entry.ID] {
			path.appendIndexedEntry(entry)
		}
		return nil
	})
	return path, err
}

// StreamBranchExport writes the selected branch as a linear parent chain.
func StreamBranchExport(source string, leafID *string, header json.RawMessage, output string) error {
	parents := map[string]*string{}
	if err := forEachSessionRow[sessionRowLinks](source, func(row sessionRowLinks) error { parents[row.ID] = row.ParentID; return nil }); err != nil {
		return err
	}
	onBranch := map[string]bool{}
	if leafID != nil {
		onBranch = sessionPathIDs(parents, *leafID)
	}
	out, err := os.Create(output)
	if err != nil {
		return fmt.Errorf("writing %s: %w", output, err)
	}
	defer out.Close()
	w := bufio.NewWriter(out)
	if _, err = w.Write(append(header, '\n')); err != nil {
		return err
	}
	prev := ""
	err = forEachSessionRow[SessionStoreEntry](source, func(e SessionStoreEntry) error {
		if !onBranch[e.ID] {
			return nil
		}
		b, err := encodeExportRow(e, optionalString(prev))
		if err != nil {
			return err
		}
		if _, err = w.Write(append(b, '\n')); err != nil {
			return err
		}
		prev = e.ID
		return nil
	})
	if err != nil {
		return err
	}
	return w.Flush()
}
