package daemon

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/core"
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
func SessionNavigationPoint(target SessionStoreEntry) (*string, *string) {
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
func customMessageEntryText(entry SessionStoreEntry) *string {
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
type BranchSummaryRunner func(oldLeaf, targetID, sessionID string, entries []SessionStoreEntry) (*BranchSummaryResult, error)
type SessionNavigationResult struct {
	BranchEntries []SessionStoreEntry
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
		result, err := run(oldLeaf, targetID, sessionID, append([]SessionStoreEntry(nil), store.Entries...))
		if err != nil {
			return SessionNavigationResult{}, err
		}
		summary = result
	}
	var summaryEntry *json.RawMessage
	if summary != nil {
		id, err := store.AppendBranchSummary(newLeaf, summary.Summary, summary.Details, summary.FromHook, summary.Usage, summary.Provider, summary.ModelID)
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

// PrepareSessionFork copies the selected branch without mutating the live store.
// position="at" forks after the selected entry; otherwise the selected user
// message is replayed in the new session and the fork ends at its parent.
func PrepareSessionFork(source *SessionFile, entryID, position, sessionDir string) (*SessionFile, *string, error) {
	if source == nil {
		return nil, nil, fmt.Errorf("session is still initializing")
	}
	store := *source
	store.Entries = append([]SessionStoreEntry(nil), source.Entries...)
	store.byID = make(map[string]int, len(source.byID))
	for id, index := range source.byID {
		store.byID[id] = index
	}
	target, ok := store.Entry(entryID)
	if !ok {
		return nil, nil, fmt.Errorf("Invalid entry ID for forking")
	}
	var leaf *string
	var selectedText *string
	if position == "at" {
		leaf = &entryID
	} else {
		text, isUser := UserEntryText(target)
		if !isUser {
			return nil, nil, fmt.Errorf("Invalid entry ID for forking")
		}
		selectedText = &text
		leaf = target.ParentID
	}
	if leaf != nil {
		if store.Path == "" {
			if err := store.ReplaceWithBranch(leaf); err != nil {
				return nil, nil, err
			}
			return &store, selectedText, nil
		}
		if sessionDir == "" {
			sessionDir = filepath.Dir(store.Path)
		}
		forked, err := store.CreateBranchedFile(*leaf, sessionDir)
		if err != nil {
			return nil, nil, err
		}
		return forked, selectedText, nil
	}
	depth := uint64(0)
	if store.Header.RLMDepth != nil {
		depth = *store.Header.RLMDepth
	}
	header := SessionHeader{ID: newBranchedSessionID(), Timestamp: NowISO(), CWD: store.Header.CWD, RLMDepth: &depth}
	if store.Path != "" {
		parent := store.Path
		header.ParentSession = &parent
		if git := core.CaptureGitContext(header.CWD); git != nil {
			header.Git, _ = json.Marshal(git)
		}
	}
	forked := &SessionFile{Header: header, byID: make(map[string]int)}
	if store.Path != "" {
		if sessionDir == "" {
			sessionDir = filepath.Dir(store.Path)
		}
		forked.Path = SessionPath(sessionDir, header.ID)
		if err := forked.Rewrite(); err != nil {
			return nil, nil, err
		}
	}
	return forked, selectedText, nil
}
