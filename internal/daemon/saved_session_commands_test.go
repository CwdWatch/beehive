package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSavedDeleteRemovesSessionDatabaseState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	transcripts, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"delete-me", "keep-me"} {
		if err := transcripts.Create(context.Background(), id, `{"type":"session","version":3,"id":"`+id+`","cwd":"/work"}`); err != nil {
			t.Fatal(err)
		}
		for _, query := range []string{
			`INSERT INTO mailbox_events(session_id,action,payload) VALUES (?, 'accepted', '{}')`,
			`INSERT INTO mailbox_ids(session_id,input_id) VALUES (?, 'input')`,
			`INSERT INTO mailbox_imports(session_id) VALUES (?)`,
			`INSERT INTO session_dirs(session_id,session_dir) VALUES (?, '/work')`,
			`INSERT INTO workflow_run_policies(session_id,policy) VALUES (?, '{}')`,
			`INSERT INTO session_subagent_policies(session_id,policy) VALUES (?, '{}')`,
			`INSERT INTO session_prompt_segments(session_id,edits) VALUES (?, '{}')`,
		} {
			if _, err := transcripts.Database().Exec(query, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	if result := DeleteSessionFile("delete-me"); !result.OK {
		t.Fatalf("delete: %+v", result)
	}
	for _, table := range []string{"mailbox_events", "mailbox_ids", "mailbox_imports", "session_dirs", "workflow_run_policies", "session_subagent_policies", "session_prompt_segments"} {
		for _, tc := range []struct {
			id   string
			want int
		}{{"delete-me", 0}, {"keep-me", 1}} {
			var count int
			if err := transcripts.Database().QueryRow("SELECT count(*) FROM "+table+" WHERE session_id = ?", tc.id).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != tc.want {
				t.Errorf("%s for %s: got %d, want %d", table, tc.id, count, tc.want)
			}
		}
	}
}

func TestReservationKeyCanonicalizesParentPath(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "parent")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(parent, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	left := NameScope{Depth: 1, Name: "worker", ParentSessionPath: &parent}
	right := NameScope{Depth: 1, Name: "worker", ParentSessionPath: &alias}
	if got, want := ReservationKey(left), ReservationKey(right); got != want {
		t.Fatalf("reservation keys differ for canonical parent aliases: %s != %s", got, want)
	}
}

func TestAgentPeerSummaryProjectsRosterFields(t *testing.T) {
	summary := map[string]any{
		"id": "active", "sessionId": "session", "runtimeKind": "subagent", "cwd": "/work",
		"isStreaming": true, "unfinishedActionCount": float64(2), "sessionName": "child",
		"parentSessionId": "parent", "workerInstanceId": "instance", "sessionFile": "/session.jsonl",
		"rlmDepth": float64(1), "rosterStatus": "running", "rlmChildId": "child-id",
	}
	got := agentPeerSummary(summary)
	want := map[string]any{
		"activeSessionId": "active", "sessionId": "session", "runtimeKind": "subagent", "cwd": "/work",
		"isStreaming": true, "unfinishedActionCount": uint64(2), "sessionName": "child",
		"parentSessionId": "parent", "workerInstanceId": "instance", "sessionPath": "/session.jsonl",
		"rlmDepth": uint64(1), "status": "running", "rlmChildId": "child-id",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("peer summary = %#v, want %#v", got, want)
	}
}

func TestContextHealthProjectUsesInclusiveThresholds(t *testing.T) {
	minToolPercent, minActiveSeconds := 10.0, uint64(4)
	query := contextHealthQuery{minToolPercent: &minToolPercent, minActiveSeconds: &minActiveSeconds, nowMS: 5000}
	summary := map[string]any{
		"activeSessionId": "active", "sessionId": "session", "sessionName": "worker",
		"parentActiveSessionId": "parent", "isStreaming": true,
		"model": map[string]any{"contextWindow": float64(1000)},
		"contextHealth": map[string]any{
			"toolOutputTokens": float64(50), "activeMsSinceCompaction": float64(1000),
			"accruingAsOfMs": float64(1000), "lastReleaseKind": "result",
			"toolResultsSinceRelease": float64(2), "compactionEpoch": "epoch",
		},
	}
	got := query.project(summary)
	wantPercent, wantActiveSeconds := 5.0, uint64(5)
	want := map[string]any{
		"activeSessionId": "active", "sessionId": "session", "sessionName": "worker",
		"parentActiveSessionId": "parent", "relationship": nil, "isStreaming": true,
		"isCompacting": false, "toolOutputTokens": uint64(50), "contextWindow": uint64(1000),
		"toolOutputPercent": &wantPercent, "lastReleaseKind": "result", "toolResultsSinceRelease": uint64(2),
		"activeSecondsSinceCompaction": &wantActiveSeconds, "compactionEpoch": "epoch",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("context health = %#v, want %#v", got, want)
	}
	query.minActiveSeconds = nil
	if got := query.project(summary); got != nil {
		t.Fatalf("tool threshold should reject the row, got %#v", got)
	}
}

func TestSavedRenameResolvesStaleActiveSessionBinding(t *testing.T) {
	sessionID, sessionFile := "durable-session", filepath.Join(t.TempDir(), "session.jsonl")
	bindings := newSessionBindingTable()
	bindings.record("old-active", &sessionID, &sessionFile)
	bindings.record("current-active", &sessionID, &sessionFile)
	worker := NewResidentWorker("current-active", WorkerDescriptor{
		WorkerID: "current-active", RootSessionID: &sessionID, RootActiveSessionID: "current-active", SessionFile: sessionFile,
	}, "")
	worker.Transition(ConnectionInstalled)
	worker.Transition(SessionCreated)
	registry := NewSessionRegistry()
	registry.Insert(worker)
	attached := NewClientSubscriptions("client", 4)
	attached.Attach(NewSessionSubscribers(), "old-active")
	s := &Supervisor{registry: registry, sessionBindings: bindings, subscribers: NewSessionSubscribers()}
	command := json.RawMessage(`{"type":"rename_saved_session","activeSessionId":"old-active"}`)
	resolved := s.ResolveClientRouteTarget(context.Background(), command, "old-active", attached)
	if resolved.Worker != worker || resolved.ReboundTo != "current-active" {
		t.Fatalf("stale saved-rename target = %#v", resolved)
	}
}

func TestSavedRenamePreservesRosterStatusLabel(t *testing.T) {
	agentDir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", agentDir)
	sessionPath := "saved"
	transcripts, err := core.TranscriptsForHome(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	header := `{"type":"session","version":3,"id":"saved","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}`
	if err := transcripts.Create(context.Background(), sessionPath, header); err != nil {
		t.Fatal(err)
	}
	workerID, statusLabel := "worker", "running"
	summary, err := json.Marshal(map[string]any{
		"sessionId": "saved", "sessionFile": sessionPath, "sessionName": "before",
		"runtimeKind": "top-level", "rlmDepth": uint64(0),
	})
	if err != nil {
		t.Fatal(err)
	}
	roster := NewAgentRoster()
	roster.WriteSummary(summary, &workerID, &statusLabel)
	events := make(chan json.RawMessage)
	close(events)
	s := &Supervisor{
		registry:            NewSessionRegistry(),
		roster:              roster,
		options:             SupervisorOptions{AgentDir: agentDir},
		pendingSessionNames: make(map[string]struct{}),
		events:              events,
	}
	payload, err := json.Marshal(map[string]string{"sessionPath": sessionPath, "name": "after"})
	if err != nil {
		t.Fatal(err)
	}
	request := clientCommandContext{
		ctx:      context.Background(),
		envelope: ParsedDaemonCommand{ID: "rename", Type: "rename_saved_session"},
		command:  DaemonCommand{Type: "rename_saved_session", Payload: payload},
	}
	result, handled := s.executeSavedSessionClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("rename result = %#v, handled=%v", result, handled)
	}
	var response map[string]any
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if response["success"] != true {
		t.Fatalf("rename response = %#v", response)
	}
	entry := roster.BySessionFile(sessionPath)
	if entry == nil || entry.StatusLabel == nil || *entry.StatusLabel != statusLabel {
		t.Fatalf("roster status label after rename = %#v, want %q", entry, statusLabel)
	}
	var got map[string]any
	if err := json.Unmarshal(entry.Summary, &got); err != nil {
		t.Fatal(err)
	}
	if got["sessionName"] != "after" {
		t.Fatalf("roster session name = %v, want after", got["sessionName"])
	}
}

func TestSavedDeleteRejectsActiveRosterSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "active.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	roster := NewAgentRoster()
	summary, err := json.Marshal(map[string]any{
		"sessionId": "durable", "activeSessionId": "active", "sessionFile": path,
		"runtimeKind": "top-level",
	})
	if err != nil {
		t.Fatal(err)
	}
	roster.WriteSummary(summary, nil, nil)
	s := &Supervisor{registry: NewSessionRegistry(), roster: roster}
	payload, err := json.Marshal(map[string]any{"sessionPath": path})
	if err != nil {
		t.Fatal(err)
	}
	request := clientCommandContext{
		ctx:      context.Background(),
		envelope: ParsedDaemonCommand{ID: "delete", Type: "delete_saved_session"},
		command:  DaemonCommand{Type: "delete_saved_session", Payload: payload},
	}
	result, handled := s.executeSavedSessionClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("delete result = %#v, handled=%v", result, handled)
	}
	var response map[string]any
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if response["success"] != false || response["error"] != "Cannot delete the currently active session" {
		t.Fatalf("active-session delete response = %#v", response)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("active session file was removed: %v", err)
	}
}

func TestSavedDeleteRejectsRegisteredRecoveringWorker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovering.jsonl")
	clientID := "owner"
	registry := NewSessionRegistry()
	registry.Insert(NewResidentWorker("active", WorkerDescriptor{
		WorkerID: "active", SessionFile: path, OwnerClientID: &clientID,
	}, ""))
	s := &Supervisor{registry: registry, roster: NewAgentRoster()}
	payload, err := json.Marshal(map[string]any{"sessionPath": path})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := clientCommandContext{
		ctx: ctx, clientID: clientID,
		envelope: ParsedDaemonCommand{ID: "delete", Type: "delete_saved_session"},
		command:  DaemonCommand{Type: "delete_saved_session", Payload: payload},
	}
	result, handled := s.executeSavedSessionClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("delete result = %#v, handled=%v", result, handled)
	}
	var response map[string]any
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if response["success"] != false || response["error"] != "Session worker is recovering; retry the delete once it is reachable" {
		t.Fatalf("recovering-worker delete response = %#v", response)
	}
}

func TestSavedDeleteForgetsBindingOnlyAfterWorkerConfirmsDeletion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		deleted bool
	}{{name: "deleted", deleted: true}, {name: "not-deleted"}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			sessionID := "session"
			bindings := newSessionBindingTable()
			bindings.record("active", &sessionID, &path)
			worker := NewResidentWorker("active", WorkerDescriptor{
				WorkerID: "active", RootSessionID: &sessionID, RootActiveSessionID: "active", SessionFile: path, Lifecycle: "ready",
			}, "")
			worker.route.Connected = true
			worker.route.SessionReady = true
			worker.commandChannel = newWorkerRequestQueue(1)
			registry := NewSessionRegistry()
			registry.Insert(worker)
			s := &Supervisor{registry: registry, sessionBindings: bindings, roster: NewAgentRoster()}
			payload, err := json.Marshal(map[string]any{"type": "delete_saved_session", "sessionPath": path})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			request := clientCommandContext{
				ctx: ctx, clientID: "client",
				envelope: ParsedDaemonCommand{ID: "delete", Type: "delete_saved_session"},
				command:  DaemonCommand{Type: "delete_saved_session", Payload: payload},
			}
			type dispatchResult struct {
				result  ClientDispatchResult
				handled bool
			}
			done := make(chan dispatchResult, 1)
			go func() {
				result, handled := s.executeSavedSessionClientCommand(request)
				done <- dispatchResult{result: result, handled: handled}
			}()
			routed, err := worker.commandChannel.receive(ctx)
			if err != nil {
				t.Fatalf("receive delete request: %v", err)
			}
			replySuccess := true
			replyPayload, err := json.Marshal(map[string]any{
				"id": "worker", "command": "delete_saved_session", "success": true, "data": map[string]any{"ok": tc.deleted},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !worker.ResolvePending(routed.RequestID, WorkerReply{Relayed: &WorkerRelay{Success: &replySuccess, Payload: replyPayload}}) {
				t.Fatal("worker request was no longer pending")
			}
			select {
			case dispatch := <-done:
				if !dispatch.handled || len(dispatch.result.Frames) != 1 {
					t.Fatalf("delete result = %#v, handled=%v", dispatch.result, dispatch.handled)
				}
			case <-ctx.Done():
				t.Fatalf("wait for delete result: %v", ctx.Err())
			}
			binding := bindings.bindingFor("active")
			if tc.deleted && binding != nil {
				t.Fatal("successful delete kept the session binding")
			}
			if !tc.deleted && binding == nil {
				t.Fatal("failed delete removed the session binding")
			}
		})
	}
}
