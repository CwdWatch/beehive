package daemon

import (
	"encoding/json"
	"fmt"
)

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

// SessionNavigationPoint uses the branch rules for user messages and custom-message entries.
func SessionNavigationPoint(target SessionEntry) (*string, *string) {
	if text, isUser := UserEntryText(target); isUser {
		return target.ParentID, &text
	}
	if target.Type == "custom_message" {
		text := customMessageEntryText(target)
		return target.ParentID, text
	}
	id := target.ID
	return &id, nil
}
func customMessageEntryText(entry SessionEntry) *string {
	raw, ok := entry.Fields["content"]
	if !ok {
		return nil
	}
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
	for _, b := range blocks {
		if b.Type == "text" {
			out += b.Text
		}
	}
	if out == "" {
		return nil
	}
	return &out
}

type BranchSummaryResult struct {
	Summary  string
	Details  json.RawMessage
	Usage    json.RawMessage
	FromHook *bool
	Provider string
	ModelID  string
}
type BranchSummaryRunner func(oldLeaf, targetID, sessionID string, entries []SessionEntry) (*BranchSummaryResult, error)
type SessionNavigationResult struct {
	BranchEntries []SessionEntry
	SummaryEntry  *json.RawMessage
	EditorText    *string
	Cancelled     bool
	Summarized    bool
}

// NavigateSessionTree moves the durable leaf and optionally appends a generated branch summary.
// The caller runs the model callback outside the store lock, then applies this atomic store update.
func NavigateSessionTree(store *SessionFile, targetID string, label *string, sessionID string, summarize bool, run BranchSummaryRunner) (SessionNavigationResult, error) {
	target, ok := store.Entry(targetID)
	if !ok {
		return SessionNavigationResult{}, fmt.Errorf("Entry %s not found", targetID)
	}
	oldLeaf := store.LeafID
	if oldLeaf == targetID {
		return SessionNavigationResult{Cancelled: false}, nil
	}
	newLeaf, editorText := SessionNavigationPoint(target)
	var summary *BranchSummaryResult
	if summarize && run != nil {
		result, err := run(oldLeaf, targetID, sessionID, append([]SessionEntry(nil), store.Entries...))
		if err != nil {
			return SessionNavigationResult{}, err
		}
		summary = result
	}
	var summaryEntry *json.RawMessage
	if summary != nil {
		var model *struct{ Provider, ID string }
		if summary.Provider != "" || summary.ModelID != "" {
			model = &struct{ Provider, ID string }{summary.Provider, summary.ModelID}
		}
		id, err := store.AppendBranchSummary(newLeaf, summary.Summary, summary.Details, summary.FromHook, summary.Usage, model)
		if err != nil {
			return SessionNavigationResult{}, err
		}
		if label != nil {
			if _, err = store.AppendLabelChange(id, label); err != nil {
				return SessionNavigationResult{}, err
			}
		}
		if entry, ok := store.Entry(id); ok {
			raw := EntryJSON(entry)
			summaryEntry = &raw
		}
	} else {
		if err := store.BranchTo(newLeaf); err != nil {
			return SessionNavigationResult{}, err
		}
		if label != nil {
			if _, err := store.AppendLabelChange(targetID, label); err != nil {
				return SessionNavigationResult{}, err
			}
		}
	}
	return SessionNavigationResult{BranchEntries: store.Branch(), SummaryEntry: summaryEntry, EditorText: editorText, Summarized: summary != nil}, nil
}
