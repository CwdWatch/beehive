package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// fakeChildNoticeSupervisor acknowledges every link request and counts them.
func fakeChildNoticeSupervisor(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	var notices atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
				reader := bufio.NewReader(conn)
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					var envelope struct {
						ID string `json:"id"`
					}
					_ = json.Unmarshal([]byte(line), &envelope)
					notices.Add(1)
					fmt.Fprintf(conn, `{"id":%q,"success":true}`+"\n", envelope.ID)
				}
			}()
		}
	}()
	return listener.Addr().String(), &notices
}

func waitChildTurnNoticeSent(t *testing.T, worker *Worker) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		var pending bool
		worker.mutateCoreForTest(t, func(c *SessionCore) { _, _, pending = pendingChildTurnNotice(c.Store.Branch(), false) })
		if !pending {
			return
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("turn-end notice was not delivered")
		}
	}
}

func newNoticeChild(t *testing.T, address string, running *atomic.Int32) *Worker {
	t.Helper()
	path := filepath.Join(t.TempDir(), "child.jsonl")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{link: NewSupervisorLink(address)}
	engine.AdoptHandles(&BuiltHandles{BackgroundBashProbe: func() int { return int(running.Load()) }})
	worker := NewWorker(WorkerConfig{ActiveSessionID: "child-active"}, engine)
	child, parent := "sub-child", "parent-durable"
	worker.Core.RLMChildID, worker.Core.ParentSessionID = &child, &parent
	worker.Core.Store = &SessionFile{Path: path}
	return worker
}

// A child that ends its turn while its own background commands still run is pausing, not
// done: it is woken again when they finish, so its parent must not be woken for it.
func TestChildTurnEndWithRunningBackgroundWorkDoesNotNotifyParent(t *testing.T) {
	address, notices := fakeChildNoticeSupervisor(t)
	var running atomic.Int32
	running.Store(1)
	worker := newNoticeChild(t, address, &running)
	worker.Core.Store.AppendMessage(json.RawMessage(`{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"Waiting for the build."}]}`), "")
	engine := worker.Engine.(*AgentSessionEngine)
	engine.beginChildTurn()
	worker.reportChildTurnEnd(context.Background(), nil, TurnSettle{Kind: TurnCompleted}, false)

	// Once the background work is gone, the same turn end does reach the parent, exactly once.
	running.Store(0)
	engine.beginChildTurn()
	worker.reportChildTurnEnd(context.Background(), nil, TurnSettle{Kind: TurnCompleted}, false)
	waitChildTurnNoticeSent(t, worker)
	if got := notices.Load(); got != 1 {
		t.Fatalf("parent received %d turn-end notices, want 1", got)
	}
}

// A child that calls rlm.end_turn() after its last background job already finished has
// nothing left that will wake it; the parent must hear about it even though no text was written.
func TestChildEndTurnWithNothingRunningNotifiesParent(t *testing.T) {
	address, notices := fakeChildNoticeSupervisor(t)
	var running atomic.Int32
	worker := newNoticeChild(t, address, &running)
	worker.Core.Store.AppendMessage(json.RawMessage(`{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"c1","name":"python_repl","arguments":{"code":"await rlm.end_turn()"}}]}`), "")
	worker.Core.Store.AppendMessage(json.RawMessage(`{"role":"toolResult","toolCallId":"c1","toolName":"python_repl","content":[{"type":"text","text":"turn ended"}]}`), "")
	engine := worker.Engine.(*AgentSessionEngine)
	engine.beginChildTurn()
	worker.reportChildTurnEnd(context.Background(), nil, TurnSettle{Kind: TurnCompleted}, false)
	waitChildTurnNoticeSent(t, worker)
	if got := notices.Load(); got != 1 {
		t.Fatalf("parent received %d turn-end notices, want 1", got)
	}
}

// A turn that is cut at a tool call because new input arrived (a bash-done notice, a parent
// message) is not a stop: the child continues immediately. Neither case may wake the parent.
func TestChildTurnCutMidWorkDoesNotNotifyParent(t *testing.T) {
	address, notices := fakeChildNoticeSupervisor(t)
	var running atomic.Int32
	worker := newNoticeChild(t, address, &running)
	worker.Core.Store.AppendMessage(json.RawMessage(`{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"c1","name":"python_repl","arguments":{"code":"print(h.output())"}}]}`), "")
	worker.Core.Store.AppendMessage(json.RawMessage(`{"role":"toolResult","toolCallId":"c1","toolName":"python_repl","content":[{"type":"text","text":"rc=0"}]}`), "")
	engine := worker.Engine.(*AgentSessionEngine)
	engine.beginChildTurn()
	worker.reportChildTurnEnd(context.Background(), nil, TurnSettle{Kind: TurnCompleted}, false)

	worker.Core.Store.AppendMessage(json.RawMessage(`{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"Checking the log."}]}`), "")
	engine.beginChildTurn()
	worker.reportChildTurnEnd(context.Background(), nil, TurnSettle{Kind: TurnCompleted}, true)
	time.Sleep(200 * time.Millisecond)
	if got := notices.Load(); got != 0 {
		t.Fatalf("parent received %d turn-end notices for a child that was still working", got)
	}
}

func TestChildInboxReminderDoesNotNotifyParent(t *testing.T) {
	for _, tc := range []struct {
		class, relationship string
		wantNotice          bool
	}{
		{"reminder", "", false},
		{"arrival", "sibling", false},
		{"arrival", "", true},
	} {
		rows := []SessionStoreEntry{
			{Type: "custom_message", Fields: map[string]json.RawMessage{
				"customType": json.RawMessage(`"inbox_notice"`),
				"details":    rawJSON(map[string]string{"class": tc.class, "fromRelationship": tc.relationship}),
			}},
			{Type: "message", ID: "end", Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"assistant","stopReason":"toolUse"}`)}},
			{Type: "message", Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"toolResult","content":"turn ended"}`)}},
		}
		if _, _, got := pendingChildTurnNotice(rows, false); got != tc.wantNotice {
			t.Errorf("%s %s: explicit end_turn notified parent=%t, want %t", tc.class, tc.relationship, got, tc.wantNotice)
		}
		rows[1].Fields["message"] = json.RawMessage(`{"role":"assistant","stopReason":"stop","content":"Acknowledged"}`)
		if _, _, got := pendingChildTurnNotice(rows[:2], true); got != tc.wantNotice {
			t.Errorf("%s %s: recovery notified parent=%t, want %t", tc.class, tc.relationship, got, tc.wantNotice)
		}
	}
}

func TestBackgroundChildWorkVisibleToParent(t *testing.T) {
	var running atomic.Int32
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{AgentDir: dir, CWD: dir})
	if err != nil {
		t.Fatal(err)
	}
	engine.AdoptHandles(&BuiltHandles{BackgroundBashProbe: func() int { return int(running.Load()) }})
	worker := NewWorker(WorkerConfig{ActiveSessionID: "child-active"}, engine)
	worker.Core.Store = NewSessionFile(dir, nil, 0)
	setCreatedForTest(worker)
	for _, busy := range []bool{true, false} {
		if busy {
			running.Store(1)
		} else {
			running.Store(0)
		}
		response := worker.HandleGetState()
		var state map[string]any
		if !response.Success || json.Unmarshal(rawJSON(response.Data), &state) != nil {
			t.Fatalf("get_state failed: %+v", response)
		}
		peer := agentPeerSummary(state)
		if (state["hasBackgroundBash"] == true) != busy || (peer["hasBackgroundBash"] == true) != busy || peer["isStreaming"] != false {
			t.Fatalf("shell running=%t: child=%v peer=%v streaming=%v", busy, state["hasBackgroundBash"], peer["hasBackgroundBash"], peer["isStreaming"])
		}
		if busy {
			passive, err := PassivatedSummary(rawJSON(state))
			var row map[string]any
			if err != nil || json.Unmarshal(passive, &row) != nil || row["hasBackgroundBash"] == true {
				t.Fatalf("passivation retained a live job: %v", err)
			}
		}
	}
}
