package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHandleAttachRejectsUncreatedSession(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	response := w.HandleAttach(json.RawMessage(`{"clientId":"client"}`))
	if response.Success || response.Type != "attach" || response.Error == nil || *response.Error != "Session is still initializing" {
		t.Fatalf("unexpected attach response: %#v", response)
	}
}

func TestHandleAttachFiltersRoutedClientCapabilities(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	response := w.HandleAttach(json.RawMessage(`{"clientId":"","capabilities":["slim_attach",42],"clientCapabilities":["windowed_snapshot",null,"custom"]}`))
	if !response.Success {
		t.Fatalf("attach failed: %#v", response)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	if string(data["client"]) != `{"id":"","capabilities":["windowed_snapshot","custom"]}` {
		t.Fatalf("client = %s", data["client"])
	}
	if _, present := data["messages"]; present {
		t.Fatal("slim attach duplicated messages")
	}
}

func TestHandleAttachEmptyStoreMessagesAndReplay(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.Store = NewSessionFile("", nil, 0)
		c.Generation = "generation"
		c.LastEventSequence = 4
	})
	response := w.HandleAttach(json.RawMessage(`{"capabilities":[],"resumeCursor":{"generation":"generation","sequence":4}}`))
	if !response.Success {
		t.Fatalf("attach failed: %#v", response)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(data["snapshot"], &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, messages := range []json.RawMessage{data["messages"], snapshot["messages"]} {
		if string(messages) != `[]` {
			t.Errorf("empty messages = %s, want []", messages)
		}
	}
	for _, cursor := range []json.RawMessage{data["lastEventCursor"], snapshot["lastEventCursor"]} {
		if string(cursor) != `{"generation":"generation","sequence":4}` {
			t.Errorf("cursor = %s", cursor)
		}
	}
	for _, key := range []string{"historyBeforeEntryId", "lastUserPromptMs"} {
		if _, present := snapshot[key]; present {
			t.Errorf("empty window unexpectedly has %s", key)
		}
	}
	if string(data["replay"]) != `{"status":"complete","fromSequence":4,"toSequence":4,"fromCursor":{"generation":"generation","sequence":4},"toCursor":{"generation":"generation","sequence":4}}` {
		t.Errorf("replay = %s", data["replay"])
	}
}

func TestHandleAttachBoundedWindowOmitsAbsentPromptTime(t *testing.T) {
	store := &SessionFile{Header: SessionHeader{ID: "session"}}
	var previous *string
	for i := 0; i < 181; i++ {
		id := fmt.Sprintf("m%03d", i)
		store.appendIndexedEntry(SessionStoreEntry{
			Type: "message", ID: id, ParentID: previous,
			Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"assistant","content":"reply"}`)},
		})
		previous = &id
	}
	store.LeafID = *previous
	store.publishStoreState()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.Store = store
		c.Generation = "generation"
		c.LastEventSequence = 4
	})
	response := w.HandleAttach(json.RawMessage(`{"capabilities":["windowed_snapshot","slim_attach"],"resumeCursor":{"generation":"generation","sequence":4}}`))
	if !response.Success {
		t.Fatalf("attach failed: %#v", response)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Snapshot map[string]json.RawMessage `json:"snapshot"`
		Replay   json.RawMessage            `json:"replay"`
	}
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	if string(data.Snapshot["historyBeforeEntryId"]) != `"m101"` {
		t.Errorf("history cursor = %s", data.Snapshot["historyBeforeEntryId"])
	}
	var messages []json.RawMessage
	if err := json.Unmarshal(data.Snapshot["messages"], &messages); err != nil || len(messages) != 80 {
		t.Errorf("window has %d messages, err %v", len(messages), err)
	}
	before := rawStringValue(data.Snapshot["historyBeforeEntryId"])
	older := store.TranscriptPage(TranscriptPage{From: "end", Limit: 100, Before: &before})
	if older == nil || len(older.Messages) != 100 || older.FirstEntryID == nil || *older.FirstEntryID != "m001" || !older.More {
		t.Errorf("expected previous page m001 through m100: %+v", older)
	}
	if _, present := data.Snapshot["lastUserPromptMs"]; present {
		t.Errorf("absent prompt time serialized as %s", data.Snapshot["lastUserPromptMs"])
	}
	if string(data.Replay) != `{"status":"complete","fromSequence":4,"toSequence":4,"fromCursor":{"generation":"generation","sequence":4},"toCursor":{"generation":"generation","sequence":4}}` {
		t.Errorf("replay = %s", data.Replay)
	}
}

func TestHandleAttachEmptyRetainedWindowOmitsPromptTime(t *testing.T) {
	stamp := uint64(123)
	store := &SessionFile{Header: SessionHeader{ID: "session"}}
	store.SetWindowView(SessionWindowView{RetainedIDs: map[string]bool{}, LastUserPromptMS: &stamp})
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.Store = store
	})
	response := w.HandleAttach(json.RawMessage(`{"capabilities":["windowed_snapshot"]}`))
	if !response.Success {
		t.Fatalf("attach failed: %#v", response)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Snapshot map[string]json.RawMessage `json:"snapshot"`
	}
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"historyBeforeEntryId", "lastUserPromptMs"} {
		if _, ok := data.Snapshot[key]; ok {
			t.Errorf("empty retained window unexpectedly has %s: %s", key, data.Snapshot[key])
		}
	}
}

func TestConnectionReleaseDropsAllItsAttaches(t *testing.T) {
	for _, token := range []string{"token", ""} {
		w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
		setCreatedForTest(w)
		for _, client := range []string{"first", "second"} {
			payload, _ := json.Marshal(map[string]string{"connectionToken": token, "clientId": client})
			if response := w.HandleAttach(payload); !response.Success {
				t.Fatal(responseError(response))
			}
		}
		w.ReleaseConnection(token)
		if len(w.attachedClients) != 0 {
			t.Errorf("token %q left attached clients: %v", token, w.attachedClients)
		}
	}
}

func TestAttachInputsCaptureSharesCoreAndLiveEngineValues(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.CWD = "/workspace"
	})
	if _, ok := w.userBash.Claim(); !ok {
		t.Fatal("user bash claim failed")
	}
	defer w.userBash.Release()

	captured, err := w.attachInputsCapture(nil)
	if err != nil {
		t.Fatal(err)
	}
	facts := captured.core.summary
	facts.actions = captured.core.sessionActions()
	summary := attachSessionSummaryFromFacts(w, facts, captured.summary)
	if captured.core.ActiveSessionID != summary.ID || captured.core.CWD != summary.Cwd {
		t.Fatalf("summary and connection core snapshots differ: %#v %#v", captured.core, summary)
	}
	if !captured.connection.isBashRunning || !captured.summary.BashRunning {
		t.Fatalf("bash state was not captured consistently: %#v", captured)
	}
	if captured.connection.thinkingLevel != captured.summary.ThinkingLevel {
		t.Fatalf("thinking level differs between captures: %q %q", captured.connection.thinkingLevel, captured.summary.ThinkingLevel)
	}
}

func TestHandleDetachReleasesOnlyItsConnectionRetention(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.RetainSessionClients("one", []string{"shared"})
	w.RetainSessionClients("two", []string{"shared"})
	response := w.HandleDetach(json.RawMessage(`{"clientId":"shared","connectionToken":"one"}`))
	if !response.Success || response.Type != "detach" {
		t.Fatalf("unexpected detach response: %#v", response)
	}
	if len(w.attachedClients) != 1 || w.attachedClients[0] != "shared" {
		t.Fatalf("shared attachment released early: %v", w.attachedClients)
	}
	if _, ok := w.attachments["one"]; ok {
		t.Fatal("detached connection retention remains")
	}
}

func TestHandleDetachReleasesClientLeases(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	question, started := w.sideQuestions.Start("question", "client")
	if !started {
		t.Fatal("side question did not start")
	}
	w.inputPauses.Acquire("active", "client", "lease")
	response := w.HandleDetach(json.RawMessage(`{"clientId":"client"}`))
	if !response.Success {
		t.Fatalf("detach failed: %#v", response)
	}
	select {
	case <-question.Done():
	case <-context.Background().Done():
		t.Fatal("unreachable")
	}
	if w.inputPauses.Paused() {
		t.Fatal("detach retained an input pause")
	}
}

func TestAttachSessionSummaryPathlessStore(t *testing.T) {
	store := &SessionFile{Header: SessionHeader{ID: "session", Timestamp: "2023-01-02T03:04:05.000Z"}}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	store.publishStoreState()
	worker.mutateCoreForTest(t, func(c *SessionCore) {
		c.Store = store
	})
	captured, err := worker.attachInputsCapture(nil)
	if err != nil {
		t.Fatal(err)
	}
	facts := captured.core.summary
	facts.actions = captured.core.sessionActions()
	summary := attachSessionSummaryFromFacts(worker, facts, captured.summary)
	if summary.SessionFile == nil || *summary.SessionFile != "" || summary.Modified != nil {
		t.Fatalf("pathless summary: sessionFile=%v modified=%v", summary.SessionFile, summary.Modified)
	}
}

func TestAttachSessionSummaryUsesStoreActivityAndFileUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	modified := time.Date(2024, 6, 7, 8, 9, 10, 0, time.UTC)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	userID := "user"
	assistantTimestamp := uint64(1_735_689_602_000)
	store := &SessionFile{
		Path:   path,
		Header: SessionHeader{ID: "session", Timestamp: "2023-01-02T03:04:05.000Z"},
		Entries: []SessionStoreEntry{
			{Type: "message", ID: userID, Fields: map[string]json.RawMessage{"message": rawJSON(map[string]any{
				"role": "user", "timestamp": assistantTimestamp - 2_000, "content": "first message",
			})}},
			{Type: "message", ID: "assistant", ParentID: &userID, Fields: map[string]json.RawMessage{"message": rawJSON(map[string]any{
				"role": "assistant", "timestamp": assistantTimestamp, "usage": map[string]uint64{"input": 12, "output": 4},
			})}},
		},
		byID:   map[string]int{userID: 0, "assistant": 1},
		LeafID: "assistant",
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	store.publishStoreState()
	worker.mutateCoreForTest(t, func(c *SessionCore) {
		c.Store = store
	})
	captured, err := worker.attachInputsCapture(nil)
	if err != nil {
		t.Fatal(err)
	}
	facts := captured.core.summary
	facts.actions = captured.core.sessionActions()
	summary := attachSessionSummaryFromFacts(worker, facts, captured.summary)

	wantModified := modified.Format("2006-01-02T15:04:05.000Z")
	if summary.Modified == nil || *summary.Modified != wantModified {
		t.Fatalf("modified = %v, want %s", summary.Modified, wantModified)
	}
	wantActivity := sessionISOFromUnixMilliseconds(assistantTimestamp)
	if summary.LastActivityAt == nil || *summary.LastActivityAt != wantActivity {
		t.Fatalf("last activity = %v, want %s", summary.LastActivityAt, wantActivity)
	}
	if summary.FirstMessage == nil || *summary.FirstMessage != "first message" {
		t.Fatalf("first message = %v", summary.FirstMessage)
	}
	setCreatedForTest(worker)
	response := worker.HandleAttach(json.RawMessage(`{}`))
	if !response.Success {
		t.Fatalf("attach failed: %#v", response)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Snapshot struct {
			Summary map[string]json.RawMessage `json:"summary"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	if usage, ok := data.Snapshot.Summary["usage"]; ok {
		t.Fatalf("path-backed store with no file usage reported in-memory usage: %s", usage)
	}
	worker.mutateCoreForTest(t, func(c *SessionCore) {
		store.Path = ""
		store.publishStoreState()
	})
	response = worker.HandleAttach(json.RawMessage(`{}`))
	encoded, err = json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	data.Snapshot.Summary = nil
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	if got := string(data.Snapshot.Summary["usage"]); got != `{"inputTokens":12,"outputTokens":4,"cost":0.0,"costBreakdown":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}` {
		t.Fatalf("pathless store usage = %s", got)
	}
}

func TestAttachConnectionStateKeepsCapturedEngineGoal(t *testing.T) {
	captured := attachInputSnapshot{
		core:       &SessionSnapshot{ActiveSessionID: "active"},
		store:      &sessionFileSnapshot{},
		connection: capturedConnectionState{goal: json.RawMessage(`{"status":"active"}`)},
	}
	state, err := json.Marshal(attachConnectionState(captured))
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Goal json.RawMessage `json:"goal"`
	}
	if err := json.Unmarshal(state, &decoded); err != nil {
		t.Fatal(err)
	}
	if string(decoded.Goal) != `{"status":"active"}` {
		t.Fatalf("goal = %s, want captured engine goal", decoded.Goal)
	}
}

func TestAttachDoesNotWaitForBusySessionLoop(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	store := NewSessionFile("/work", nil, 0)
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"committed"}`), "")
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.Created, c.Store = true, store
	})
	release := w.holdSessionLoopForTest(t)
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"later"}`), "")
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleAttach(json.RawMessage(`{"clientId":"client"}`)) }()
	select {
	case response := <-done:
		release()
		if !response.Success {
			t.Fatal(response.Error)
		}
		encoded, err := json.Marshal(response.Data)
		if err != nil {
			t.Fatal(err)
		}
		var decoded struct {
			Snapshot struct {
				Messages []json.RawMessage `json:"messages"`
			} `json:"snapshot"`
		}
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		if len(decoded.Snapshot.Messages) != 1 || string(decoded.Snapshot.Messages[0]) != `{"role":"user","content":"committed"}` {
			t.Fatalf("snapshot messages = %s", encoded)
		}
		next := w.HandleAttach(json.RawMessage(`{"clientId":"client"}`))
		encoded, err = json.Marshal(next.Data)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		if len(decoded.Snapshot.Messages) != 2 {
			t.Fatalf("updated snapshot messages = %s", encoded)
		}
	case <-time.After(5 * time.Second):
		release()
		<-done
		t.Fatal("attach waited for busy session loop")
	}
}

func TestAttachWindowViewDoesNotAliasRetainedIDs(t *testing.T) {
	store := NewSessionFile("/work", nil, 0)
	first := store.AppendMessage(json.RawMessage(`{"role":"user","content":"first"}`), "")
	second := store.AppendMessage(json.RawMessage(`{"role":"assistant","content":"second"}`), "")
	ids := map[string]bool{first: true, second: true}
	store.SetWindowView(SessionWindowView{LoadedEntries: 2, RetainedIDs: ids})
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.mutateCoreForTest(t, func(c *SessionCore) {
		c.Created, c.Store = true, store
	})
	delete(ids, first)
	response := w.HandleAttach(json.RawMessage(`{"capabilities":["windowed_snapshot"]}`))
	if !response.Success {
		t.Fatal(response.Error)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Snapshot struct {
			Messages []json.RawMessage `json:"messages"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Snapshot.Messages) != 2 {
		t.Fatalf("retained transcript changed: %s", encoded)
	}
}
