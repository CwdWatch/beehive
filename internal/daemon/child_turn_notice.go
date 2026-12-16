package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// sendChildTurnNotice uses the ordinary agent-message path so the parent is woken.
func sendChildTurnNotice(ctx context.Context, link *SupervisorLink, from, parent, noticeID, answer string) error {
	message := "Automatic child turn-end notice: the child finished its turn without sending a message to its parent."
	if answer != "" {
		message += "\nFinal assistant text: " + answer
	}
	runes := []rune(message)
	chunkSize := core.DefaultAgentMessageMaxChars - 128
	parts := (len(runes) + chunkSize - 1) / chunkSize
	for i := 0; i < parts; i++ {
		part := string(runes[i*chunkSize : min((i+1)*chunkSize, len(runes))])
		if parts > 1 {
			part = fmt.Sprintf("Child turn-end notice, part %d/%d:\n%s\n[end of part]", i+1, parts, part)
		}
		if _, err := link.RequestSuccessContext(ctx, map[string]any{"type": "send_message", "targetActiveSessionId": parent, "fromActiveSessionId": from, "messageId": fmt.Sprintf("%s:%d", noticeID, i), "message": part, "agentOrigin": true}, 30*time.Second); err != nil {
			return err
		}
	}
	return nil
}

func spawnTaskBatch(batch []QueuedItem) bool {
	for _, item := range batch {
		var row struct {
			Details struct {
				ID string `json:"id"`
			} `json:"details"`
		}
		if json.Unmarshal(item.CustomMessage, &row) == nil && strings.HasPrefix(row.Details.ID, "spawn:") {
			return true
		}
	}
	return false
}

func (w *Worker) reportChildTurnEnd(ctx context.Context, batch []QueuedItem, settle TurnSettle, moreQueued bool) {
	engine, ok := w.Engine.(*AgentSessionEngine)
	// More queued input means the child starts its next turn immediately.
	if !ok || engine.link == nil || !engine.childTurnNeedsNotice() || spawnTaskBatch(batch) || settle.Kind != TurnCompleted || moreQueued {
		return
	}
	// The child is pausing for its own background commands and is woken again when they
	// finish; waking the parent now only floods it.
	if w.OutstandingBackgroundJobs() > 0 {
		return
	}
	w.queueChildTurnNotice(ctx, false)
}

func (w *Worker) queueChildTurnNotice(ctx context.Context, recovery bool) {
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok || engine.link == nil {
		return
	}
	var store *SessionFile
	var from, parent, turnID, answer, noticeID, generation string
	var pending bool
	loop, release := w.acquireSessionLoop()
	err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.RLMChildID == nil || session.Store == nil {
			return nil
		}
		parent = valueOr(session.ParentSessionID, "")
		if parent == "" {
			parent = valueOr(session.ParentActiveSessionID, "")
		}
		if parent == "" {
			return nil
		}
		store, from, generation = session.Store, session.ActiveSessionID, session.Generation
		turnID, answer, pending = pendingChildTurnNotice(store.Branch(), recovery)
		noticeID = "child-turn:" + store.Header.ID + ":" + turnID
		if turnID == "" {
			noticeID = fmt.Sprintf("%s:%x", noticeID, sha256.Sum256([]byte(answer)))
		}
		return nil
	})
	release()
	if err != nil || store == nil {
		return
	}
	if !pending {
		return
	}
	go func() {
		sent := false
		for {
			if !sent {
				if err := sendChildTurnNotice(ctx, engine.link, from, parent, noticeID, answer); err != nil {
					fmt.Fprintf(os.Stderr, "bh-daemon: child turn-end notice delivery failed: %v\n", err)
				} else {
					sent = true
				}
			}
			if sent {
				if turnID == "" {
					return
				}
				loop, release := w.acquireSessionLoop()
				err := loop.Do(context.Background(), func(session *SessionCore) error {
					if session == nil || session.Store != store || session.Generation != generation {
						return nil
					}
					start := len(store.Entries)
					data, _ := json.Marshal(map[string]string{"turnId": turnID})
					store.AppendEntry("custom", map[string]json.RawMessage{"customType": json.RawMessage(`"rlm_turn_end_notice"`), "data": data}, time.Now().UTC().Format(time.RFC3339Nano))
					return store.PersistAppended(start)
				})
				release()
				if err == nil {
					return
				}
				fmt.Fprintf(os.Stderr, "bh-daemon: child turn-end notice marker failed: %v\n", err)
				return
			}
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
}

// pendingChildTurnNotice reconstructs the latest unanswered completed turn from the active branch.
// A live turn end may finish with rlm.end_turn() and no text; the caller has already checked that
// the child has no background work left. Recovery cannot check that, so it keeps the old rule of a
// final text answer, which also avoids re-sending stale text-free turns after a restart.
func pendingChildTurnNotice(rows []SessionStoreEntry, recovery bool) (string, string, bool) {
	answerIndex := -1
	answer := ""
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Type == "custom_message" {
			return "", "", false
		}
		if rows[i].Type != "message" {
			continue
		}
		var message struct {
			Role       string          `json:"role"`
			StopReason string          `json:"stopReason"`
			Content    json.RawMessage `json:"content"`
		}
		if json.Unmarshal(rows[i].Fields["message"], &message) != nil {
			continue
		}
		if message.Role == "user" {
			return "", "", false
		}
		if message.Role != "assistant" {
			continue
		}
		if message.StopReason != "stop" && (recovery || message.StopReason != "toolUse") {
			if recovery {
				continue
			}
			return "", "", false
		}
		answer = assistantText(message.Content)
		if recovery && strings.TrimSpace(answer) == "" {
			return "", "", false
		}
		// A turn that ends at a tool call is a stop only when the child called rlm.end_turn();
		// otherwise new input cut the turn and the child keeps working.
		if message.StopReason == "toolUse" && !endedTurnAfter(rows[i+1:]) {
			return "", "", false
		}
		answerIndex = i
		break
	}
	if answerIndex < 0 {
		return "", "", false
	}
	id := rows[answerIndex].ID
	for _, row := range rows[answerIndex+1:] {
		var typ string
		_ = json.Unmarshal(row.Fields["customType"], &typ)
		var marker struct {
			TurnID string `json:"turnId"`
		}
		_ = json.Unmarshal(row.Fields["data"], &marker)
		if row.Type == "custom" && typ == "rlm_turn_end_notice" && marker.TurnID == id {
			return "", "", false
		}
	}
	for i := answerIndex - 1; i >= 0; i-- {
		row := rows[i]
		if row.Type == "custom_message" {
			// Sibling coordination and reminders about already delivered mail
			// are not new requests from the parent, including after recovery.
			var kind string
			var details struct {
				Class            string `json:"class"`
				FromRelationship string `json:"fromRelationship"`
			}
			_ = json.Unmarshal(row.Fields["customType"], &kind)
			if json.Unmarshal(row.Fields["details"], &details) == nil {
				if kind == types.InboxNoticeCustomType && details.Class == types.InboxNoticeClassReminder {
					return "", "", false
				}
				if details.FromRelationship == core.AgentFamilySibling.String() {
					return "", "", false
				}
			}
			break
		}
		if row.Type != "message" {
			continue
		}
		var message map[string]any
		if json.Unmarshal(row.Fields["message"], &message) != nil {
			continue
		}
		if message["role"] == "user" {
			break
		}
		if messageHasParentReceipt(message) {
			return "", "", false
		}
	}
	return id, answer, id != ""
}

func endedTurnAfter(rows []SessionStoreEntry) bool {
	for _, row := range rows {
		var message struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if row.Type == "message" && json.Unmarshal(row.Fields["message"], &message) == nil && message.Role == "toolResult" {
			text := assistantText(message.Content)
			if strings.Contains(text, "'endedTurn': True") || strings.Contains(text, "turn ended") {
				return true
			}
		}
	}
	return false
}

func assistantText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(content, &blocks)
	for _, block := range blocks {
		if block.Type == "text" {
			text += block.Text
		}
	}
	return text
}

func messageHasParentReceipt(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		if v["receiverRole"] == "parent" && v["id"] != nil {
			return true
		}
		for _, child := range v {
			if messageHasParentReceipt(child) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if messageHasParentReceipt(child) {
				return true
			}
		}
	}
	return false
}
