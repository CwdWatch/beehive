package daemon

import "encoding/json"

// SessionTreeEntry carries the persisted branch row fields used for navigation anchors.
type SessionTreeEntry struct {
	ID       string                     `json:"id"`
	ParentID *string                    `json:"parentId"`
	Type     string                     `json:"type"`
	Fields   map[string]json.RawMessage `json:"-"`
}

// CustomMessageText returns string content or concatenated text blocks for custom entries.
func CustomMessageText(entry SessionTreeEntry) *string {
	raw := entry.Fields["content"]
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return &text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	out := ""
	for _, block := range blocks {
		if block.Type == "text" {
			out += block.Text
		}
	}
	if out == "" {
		return nil
	}
	return &out
}

// NavigationPoint selects the parent of user/custom-message entries, and the entry itself otherwise.
func NavigationPoint(target SessionTreeEntry, userEntryText *string) (*string, *string) {
	if userEntryText != nil {
		return target.ParentID, userEntryText
	}
	if target.Type == "custom_message" {
		return target.ParentID, CustomMessageText(target)
	}
	id := target.ID
	return &id, nil
}
