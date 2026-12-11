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

// A child that ends its turn while its own background commands still run is pausing, not
// done: it is woken again when they finish, so its parent must not be woken for it.
func TestChildTurnEndWithRunningBackgroundWorkDoesNotNotifyParent(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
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
	path := filepath.Join(t.TempDir(), "child.jsonl")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{link: NewSupervisorLink(listener.Addr().String())}
	var running atomic.Int32
	running.Store(1)
	engine.AdoptHandles(&BuiltHandles{BackgroundBashProbe: func() int { return int(running.Load()) }})
	worker := NewWorker(WorkerConfig{ActiveSessionID: "child-active"}, engine)
	child, parent := "sub-child", "parent-durable"
	worker.Core.RLMChildID, worker.Core.ParentSessionID = &child, &parent
	worker.Core.Store = &SessionFile{Path: path}
	worker.Core.Store.AppendMessage(json.RawMessage(`{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"Waiting for the build."}]}`), "")
	engine.beginChildTurn()
	worker.reportChildTurnEnd(context.Background(), nil, TurnSettle{Kind: TurnCompleted})

	// Once the background work is gone, the same turn end does reach the parent, exactly once.
	running.Store(0)
	engine.beginChildTurn()
	worker.reportChildTurnEnd(context.Background(), nil, TurnSettle{Kind: TurnCompleted})
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		var pending bool
		worker.mutateCoreForTest(t, func(c *SessionCore) { _, _, pending = pendingChildTurnNotice(c.Store.Branch()) })
		if !pending {
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("turn-end notice was not delivered after background work finished")
		}
	}
	if got := notices.Load(); got != 1 {
		t.Fatalf("parent received %d turn-end notices, want 1", got)
	}
}
