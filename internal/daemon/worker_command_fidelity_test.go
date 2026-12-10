package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestACPBusyCheckDoesNotWaitForBusySessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(c *SessionCore) { c.Busy = true })
	release := worker.holdSessionLoopForTest(t)
	defer release()
	done := make(chan DaemonResponse, 1)
	go func() {
		done <- worker.HandleReplaceAcpMcpServers(json.RawMessage(`{"ownerId":"owner","servers":[{"type":"stdio","name":"x","command":"cat"}]}`))
	}()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if !early {
		response = <-done
	}
	if !early {
		t.Fatal("ACP busy check waited for busy session loop")
	}
	if response.Success {
		t.Fatal("busy server replacement succeeded")
	}
}

func TestACPFallbackManagerWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	done := make(chan *core.MCPManager, 1)
	go func() { manager, _ := worker.replaceAcpMCPManager(); done <- manager }()
	var early bool
	var manager *core.MCPManager
	select {
	case manager = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		manager = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("fallback manager bypassed session loop")
	}
	if manager == nil {
		t.Fatal("fallback manager unavailable")
	}
}

type workerKernelBashEngineFake struct {
	SessionEngine
	action     string
	activityID *string
	lines      uint64
	result     any
	calls      int
}

func (e *workerKernelBashEngineFake) BashActivity(_ context.Context, action string, activityID *string, lines uint64) (any, error) {
	e.calls++
	e.action, e.lines = action, lines
	if activityID != nil {
		value := *activityID
		e.activityID = &value
	}
	return e.result, nil
}

func workerResponseDataObject(t *testing.T, response DaemonResponse) map[string]json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}

func TestWorkerKernelBashCommandsMatchRustWireFields(t *testing.T) {
	listEngine := &workerKernelBashEngineFake{result: map[string]any{
		"activities": []any{map[string]any{"id": "activity-1"}},
		"event":      "kernel_event",
		"status":     "running",
		"reason":     "internal",
		"id":         "kernel-request",
		"activityId": "internal-activity",
	}}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, listEngine)
	setCreatedForTest(worker)
	list := worker.DispatchCommand(context.Background(), "list_kernel_bash", json.RawMessage(`{"activityId":null}`))
	if !list.Success || list.Type != "list_kernel_bash" {
		t.Fatalf("list_kernel_bash = %+v", list)
	}
	listFields := workerResponseDataObject(t, list)
	if len(listFields) != 1 || string(listFields["activities"]) != `[{"id":"activity-1"}]` {
		t.Fatalf("list data = %s", string(mustJSON(list.Data)))
	}
	if listEngine.action != "list" || listEngine.lines != 50 || listEngine.activityID != nil {
		t.Fatalf("list engine call = action %q, id %v, lines %d", listEngine.action, listEngine.activityID, listEngine.lines)
	}

	tailEngine := &workerKernelBashEngineFake{result: map[string]any{
		"content":    "last lines",
		"event":      "kernel_event",
		"status":     "complete",
		"reason":     "internal",
		"id":         "kernel-request",
		"activityId": "internal-activity",
	}}
	worker = NewWorker(WorkerConfig{ActiveSessionID: "active"}, tailEngine)
	setCreatedForTest(worker)
	tail := worker.DispatchCommand(context.Background(), "tail_kernel_bash", json.RawMessage(`{"activityId":"activity-7","lines":12}`))
	if !tail.Success || tail.Type != "tail_kernel_bash" {
		t.Fatalf("tail_kernel_bash = %+v", tail)
	}
	tailFields := workerResponseDataObject(t, tail)
	if len(tailFields) != 2 || string(tailFields["content"]) != `"last lines"` || string(tailFields["id"]) != `"activity-7"` {
		t.Fatalf("tail data = %s", string(mustJSON(tail.Data)))
	}
	if tailEngine.action != "tail" || tailEngine.activityID == nil || *tailEngine.activityID != "activity-7" || tailEngine.lines != 12 {
		t.Fatalf("tail engine call = action %q, id %v, lines %d", tailEngine.action, tailEngine.activityID, tailEngine.lines)
	}

	missingID := worker.DispatchCommand(context.Background(), "kill_kernel_bash", nil)
	if missingID.Success || missingID.Error == nil || *missingID.Error != "activityId is required" || tailEngine.calls != 1 {
		t.Fatalf("kill without activity id = %+v; engine calls %d", missingID, tailEngine.calls)
	}
}

type workerAcpMcpEngineFake struct {
	SessionEngine
	manager *core.MCPManager
}

func (e *workerAcpMcpEngineFake) ACPMCPManager() *core.MCPManager { return e.manager }

func TestWorkerReplaceAcpMcpServersOwnerAndBusySemantics(t *testing.T) {
	manager := core.NewMCPManager(core.MCPManagerOptions{})
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, &workerAcpMcpEngineFake{manager: manager})
	servers := json.RawMessage(`{"ownerId":"owner-a","servers":[{"type":"stdio","name":"demo","command":"cat","args":["-u"],"cwd":"/tmp","env":{"TOKEN":"x"}}]}`)
	set := worker.DispatchCommand(context.Background(), "replace_acp_mcp_servers", servers)
	if !set.Success || set.Type != "replace_acp_mcp_servers" || set.Data != nil {
		t.Fatalf("replace_acp_mcp_servers = %+v", set)
	}
	got := manager.GetAcpServers()
	if len(got) != 1 || got[0].Name != "demo" || got[0].Command != "cat" || len(got[0].Args) != 1 || got[0].Args[0] != "-u" {
		t.Fatalf("installed ACP servers = %+v", got)
	}

	worker.mutateCoreForTest(t, func(c *SessionCore) { c.Busy = true })
	busy := worker.DispatchCommand(context.Background(), "replace_acp_mcp_servers", servers)
	if busy.Success || busy.Error == nil || *busy.Error != "Cannot replace ACP MCP servers while the agent is running" {
		t.Fatalf("busy replacement = %+v", busy)
	}
	clear := worker.DispatchCommand(context.Background(), "replace_acp_mcp_servers", json.RawMessage(`{"ownerId":"owner-a","servers":[]}`))
	if !clear.Success || len(manager.GetAcpServers()) != 0 {
		t.Fatalf("busy clear = %+v, servers %+v", clear, manager.GetAcpServers())
	}

	fallback := NewWorker(WorkerConfig{ActiveSessionID: "fallback"}, nil)
	fallbackSet := fallback.DispatchCommand(context.Background(), "replace_acp_mcp_servers", json.RawMessage(`{"ownerId":"owner-b","servers":[{"type":"stdio","name":"fallback","command":"cat"}]}`))
	if !fallbackSet.Success || fallback.acpMCP == nil || len(fallback.acpMCP.GetAcpServers()) != 1 {
		t.Fatalf("fallback manager replacement = %+v, manager %+v", fallbackSet, fallback.acpMCP)
	}
}
