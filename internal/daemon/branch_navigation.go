package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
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
	return customMessageContentText(entry.Fields["content"])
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
		return target.ParentID, customMessageContentText(target.Fields["content"])
	}
	id := target.ID
	return &id, nil
}
func customMessageContentText(raw json.RawMessage) *string {
	var text *string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	var out strings.Builder
	for _, block := range blocks {
		fields := rawObject(block)
		if rawStringValue(fields["type"]) == "text" {
			out.WriteString(rawStringValue(fields["text"]))
		}
	}
	return optionalString(out.String())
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
	if leaf := store.ActiveLeafID(); leaf != nil && *leaf == targetID {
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
	store := source
	if _, windowed := source.windowView(); windowed {
		var err error
		store, err = source.openPathTo(entryID)
		if err != nil {
			return nil, nil, err
		}
		if store == nil {
			return nil, nil, fmt.Errorf("Invalid entry ID for forking")
		}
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
			forked := cloneSessionFile(store)
			if err := forked.ReplaceWithBranch(leaf); err != nil {
				return nil, nil, err
			}
			return forked, selectedText, nil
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
	depth := uint32(0)
	if store.Header.RLMDepth != nil {
		depth = uint32(*store.Header.RLMDepth)
	}
	forked := NewSessionFile(store.Header.CWD, optionalString(store.Path), depth)
	if store.Path != "" {
		if sessionDir == "" {
			sessionDir = filepath.Dir(store.Path)
		}
		forked.Path = SessionPath(sessionDir, forked.Header.ID)
		if err := forked.Rewrite(); err != nil {
			return nil, nil, err
		}
	}
	return forked, selectedText, nil
}

// AbortBranchSummary cancels the current summary without disturbing ordinary turns.
func (w *Worker) AbortBranchSummary() error {
	loop, release := w.acquireSessionLoop()
	defer release()
	var cancel context.CancelFunc
	if err := loop.Do(context.Background(), func(*SessionCore) error {
		cancel = w.branchSummaryCancel
		return nil
	}); err != nil {
		return err
	}
	if cancel != nil {
		cancel()
	}
	return nil
}

// HandleGetSessionTree returns all stored nodes and the current leaf.
func (w *Worker) HandleGetSessionTree() DaemonResponse {
	const command = "get_session_tree"
	snapshot := w.coreSnapshot()
	if snapshot.storeSlot == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	store := snapshot.storeSlot.Load()
	if store == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	var leaf *string
	if store.HasActiveLeaf {
		value := store.ActiveLeafID
		leaf = &value
	}
	if !store.windowed {
		view := &SessionFile{Entries: store.entries}
		return responseSuccess(nil, command, map[string]any{"flatNodes": view.FlatTree(), "leafId": leaf})
	}
	nodes, err := StreamFlatTree(store.Path)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, map[string]any{"flatNodes": nodes, "leafId": leaf})
}

// HandleGetUserMessagesForForking returns user messages with textual content.
func (w *Worker) HandleGetUserMessagesForForking() DaemonResponse {
	const command = "get_user_messages_for_forking"
	snapshot := w.coreSnapshot()
	if snapshot.storeSlot == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	store := snapshot.storeSlot.Load()
	if store == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	if !store.windowed {
		view := &SessionFile{Entries: store.entries}
		return responseSuccess(nil, command, map[string]any{"messages": view.UserMessagesForForking()})
	}
	messages, err := StreamUserMessages(store.Path)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, map[string]any{"messages": messages})
}

// hydrateBranchHistory makes older entry IDs addressable without changing the selected branch.
func (w *Worker) hydrateBranchHistory() error {
	snapshot := w.coreSnapshot()
	if snapshot.storeSlot == nil {
		return nil
	}
	view := snapshot.storeSlot.Load()
	if view == nil || !view.windowed {
		return nil
	}
	path := view.Path
	full, err := OpenSessionFile(path)
	if err != nil {
		return err
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	return loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Store == nil || &session.Store.published != snapshot.storeSlot || session.Store.Path != path {
			return fmt.Errorf("Session changed while reading history")
		}
		store := session.Store
		window, windowed := store.windowView()
		if !windowed {
			return nil
		}
		full.mergeWindowTail(store.Entries[window.LoadedEntries:])
		store.Entries, store.byID, store.chain = full.Entries, full.byID, full.chain
		store.ClearWindowView()
		return nil
	})
}

// HandleSetSessionEntryLabel persists a label update on an existing transcript entry.
func (w *Worker) HandleSetSessionEntryLabel(payload json.RawMessage) DaemonResponse {
	var request struct {
		EntryID string  `json:"entryId"`
		Label   *string `json:"label"`
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return responseFailure(nil, "set_session_entry_label", err.Error(), nil)
	}
	if err := w.hydrateBranchHistory(); err != nil {
		return responseFailure(nil, "set_session_entry_label", err.Error(), nil)
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Store == nil {
			return fmt.Errorf("Session is still initializing")
		}
		_, err := session.Store.AppendLabelChange(request.EntryID, request.Label)
		return err
	})
	if err != nil {
		return responseFailure(nil, "set_session_entry_label", err.Error(), nil)
	}
	return responseSuccess(nil, "set_session_entry_label", nil)
}

type branchSummaryEngine interface {
	RunBranchSummary(context.Context, BranchSummaryRequest) BranchSummaryOutcome
}
type branchContextRebuilder interface {
	RebuildSessionContext([]types.FileEntry, core.GoalBranchReload) error
}

// HandleNavigateTree moves the durable leaf, optionally summarizing the abandoned branch.
func (w *Worker) HandleNavigateTree(ctx context.Context, payload json.RawMessage) (response DaemonResponse) {
	var request struct {
		TargetID            string  `json:"targetId"`
		Summarize           bool    `json:"summarize"`
		CustomInstructions  *string `json:"customInstructions"`
		ReplaceInstructions bool    `json:"replaceInstructions"`
		Label               *string `json:"label"`
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return responseFailure(nil, "navigate_tree", err.Error(), nil)
	}
	if err := w.hydrateBranchHistory(); err != nil {
		return responseFailure(nil, "navigate_tree", err.Error(), nil)
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var store *SessionFile
	var target SessionStoreEntry
	var oldLeaf, sessionID string
	var fileEntries []types.FileEntry
	var wasSuspended, busy, unchanged bool
	err := loop.Do(ctx, func(session *SessionCore) error {
		if session == nil || session.Store == nil {
			return fmt.Errorf("Session is still initializing")
		}
		store = session.Store
		var ok bool
		target, ok = store.Entry(request.TargetID)
		if !ok {
			return fmt.Errorf("Entry %s not found", request.TargetID)
		}
		oldLeaf, sessionID = store.LeafID, store.Header.ID
		if leaf := store.ActiveLeafID(); leaf != nil && *leaf == request.TargetID {
			unchanged = true
			return nil
		}
		wasSuspended = session.QueuedInputSuspended
		session.QueuedInputSuspended = true
		busy = session.Busy
		if busy {
			session.AbortRequested, session.TurnCancelled, session.SuppressAbortedRow = true, true, true
		}
		return nil
	})
	if err != nil {
		return responseFailure(nil, "navigate_tree", err.Error(), nil)
	}
	if unchanged {
		return responseSuccess(nil, "navigate_tree", map[string]any{"cancelled": false})
	}
	defer func() {
		if err := loop.Do(context.Background(), func(session *SessionCore) error {
			if session != nil && session.Store == store {
				session.QueuedInputSuspended = wasSuspended
			}
			return nil
		}); err != nil {
			response = responseFailure(nil, "navigate_tree", fmt.Sprintf("Could not restore queued input: %v", err), nil)
		}
		w.signalStateChanged()
	}()
	if busy {
		w.Engine.AbortInFlightTurn()
	}
	if err := w.WaitForIdle(ctx); err != nil {
		return responseFailure(nil, "navigate_tree", err.Error(), nil)
	}
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Store != store {
			return fmt.Errorf("Session changed during navigation")
		}
		session.SuppressAbortedRow = false
		if request.Summarize {
			fileEntries = make([]types.FileEntry, 0, len(store.Entries))
			for _, entry := range store.Entries {
				if fileEntry, ok := EntryAsFileEntry(entry); ok {
					fileEntries = append(fileEntries, fileEntry)
				}
			}
		}
		return nil
	}); err != nil {
		return responseFailure(nil, "navigate_tree", err.Error(), nil)
	}

	newLeaf, editorText := SessionNavigationPoint(target)
	var pending *BranchSummaryResult
	if request.Summarize {
		var oldLeafID *string
		if oldLeaf != "" {
			oldLeafID = &oldLeaf
		}
		collected := core.CollectEntriesForBranchSummary(fileEntries, oldLeafID, request.TargetID)
		if len(collected.Entries) != 0 {
			engine, ok := w.Engine.(branchSummaryEngine)
			if !ok {
				return responseFailure(nil, "navigate_tree", "Branch summaries are not available in this session", nil)
			}
			summaryEntries := make([]json.RawMessage, 0, len(collected.Entries))
			for _, entry := range collected.Entries {
				encoded, err := json.Marshal(entry)
				if err != nil {
					return responseFailure(nil, "navigate_tree", fmt.Sprintf("Could not encode branch-summary entry: %v", err), nil)
				}
				summaryEntries = append(summaryEntries, encoded)
			}
			summaryCtx, cancel := context.WithCancel(ctx)
			var sequence uint64
			if err := loop.Do(context.Background(), func(session *SessionCore) error {
				if session == nil || session.Store != store {
					return fmt.Errorf("Session changed during navigation")
				}
				w.branchSummarySequence++
				sequence = w.branchSummarySequence
				w.branchSummaryCancel = cancel
				return nil
			}); err != nil {
				cancel()
				return responseFailure(nil, "navigate_tree", err.Error(), nil)
			}
			outcome := engine.RunBranchSummary(summaryCtx, BranchSummaryRequest{Entries: summaryEntries, CustomInstructions: request.CustomInstructions, ReplaceInstructions: request.ReplaceInstructions, SessionID: sessionID})
			cancel()
			if err := loop.Do(context.Background(), func(session *SessionCore) error {
				if session != nil && session.Store == store && w.branchSummarySequence == sequence {
					w.branchSummaryCancel = nil
				}
				return nil
			}); err != nil {
				return responseFailure(nil, "navigate_tree", err.Error(), nil)
			}
			switch outcome.Kind {
			case "complete":
				if outcome.Run != nil {
					result := &BranchSummaryResult{Summary: outcome.Run.Summary, Details: outcome.Run.Details, Usage: outcome.Run.Usage}
					if len(outcome.Run.Model) > 1 {
						result.Provider, result.ModelID = outcome.Run.Model[0], outcome.Run.Model[1]
					}
					pending = result
				}
			case "aborted":
				return responseSuccess(nil, "navigate_tree", map[string]any{"cancelled": true, "aborted": true})
			default:
				return responseFailure(nil, "navigate_tree", outcome.Error, nil)
			}
		}
	}
	var summaryEntry *json.RawMessage
	var branch []types.FileEntry
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Store == nil {
			return fmt.Errorf("Session is still initializing")
		}
		if session.Store != store {
			return fmt.Errorf("Session changed during navigation")
		}
		if pending != nil {
			id, err := store.AppendBranchSummary(newLeaf, pending.Summary, pending.Details, pending.FromHook, pending.Usage, pending.Provider, pending.ModelID)
			if err != nil {
				return err
			}
			if request.Label != nil {
				if _, err := store.AppendLabelChange(id, request.Label); err != nil {
					return err
				}
			}
			if entry, exists := store.Entry(id); exists {
				raw := EntryJSON(entry)
				summaryEntry = &raw
			}
		} else {
			if err := store.BranchTo(newLeaf); err != nil {
				return err
			}
			if request.Label != nil {
				if _, err := store.AppendLabelChange(request.TargetID, request.Label); err != nil {
					return err
				}
			}
		}
		branch = store.BranchFileEntries()
		activeMS, epoch := store.CompactionClockState()
		session.RestoreCompactionClock(activeMS, epoch)
		return nil
	})
	if err != nil {
		return responseFailure(nil, "navigate_tree", err.Error(), nil)
	}

	if rebuilder, ok := w.Engine.(branchContextRebuilder); ok {
		reload := core.GoalBranchReloadFaithfulBranch
		if pending != nil {
			reload = core.GoalBranchReloadSameTimeline
		}
		if err := rebuilder.RebuildSessionContext(branch, reload); err != nil {
			return responseFailure(nil, "navigate_tree", err.Error(), nil)
		}
		if engine, ok := w.Engine.(*AgentSessionEngine); ok {
			if goal := engine.GoalUpdateAfterRebuild(); len(goal) != 0 {
				w.emitEngineWorkerEvent(map[string]any{"type": "goal_update", "goal": goal})
			}
		}
	}
	data := map[string]any{"cancelled": false}
	if editorText != nil {
		data["editorText"] = *editorText
	}
	if summaryEntry != nil {
		data["summaryEntry"] = *summaryEntry
	}
	return responseSuccess(nil, "navigate_tree", data)
}
