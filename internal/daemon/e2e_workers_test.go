package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "worker" {
		goalWatchdogTick, goalIdleRetryAfter = 100*time.Millisecond, 500*time.Millisecond
		if err := RunWorker(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	code := m.Run()
	killTestWorkers()
	if workerTestRuntime.root != "" {
		if err := os.RemoveAll(workerTestRuntime.root); err != nil {
			fmt.Fprintln(os.Stderr, "remove worker test runtime:", err)
			code = 1
		}
	}
	os.Exit(code)
}

// killTestWorkers stops worker processes the end-to-end test leaves behind; workers outlive a
// graceful daemon restart by design, so no supervisor owns them at the end.
func killTestWorkers() {
	procs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, proc := range procs {
		cmdline, err := os.ReadFile(proc)
		if err != nil || string(cmdline) != os.Args[0]+"\x00worker\x00" {
			continue
		}
		var pid int
		if _, err := fmt.Sscanf(proc, "/proc/%d/cmdline", &pid); err == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			for {
				if alive, err := IsProcessAlive(uint32(pid)); err != nil || !alive {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	}
}

type e2eFixture struct {
	t          *testing.T
	conn       net.Conn
	enc        *json.Encoder
	dec        *json.Decoder
	requests   chan string
	cancel     context.CancelFunc
	done       chan error
	supervisor *Supervisor
}

func (f *e2eFixture) command(cmd map[string]any) map[string]any {
	f.t.Helper()
	if err := f.conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		f.t.Fatal(err)
	}
	id := fmt.Sprintf("cmd-%d", time.Now().UnixNano())
	if err := f.enc.Encode(map[string]any{"type": "command", "id": id, "protocol": map[string]any{"name": "beehive.daemon", "version": 7}, "command": cmd}); err != nil {
		f.t.Fatal(err)
	}
	for {
		var row map[string]any
		if err := f.dec.Decode(&row); err != nil {
			f.t.Fatal(err)
		}
		if row["id"] == id {
			if row["success"] != true {
				f.t.Fatalf("%s failed: %#v", cmd["type"], row)
			}
			return row
		}
	}
}
func TestE2EWorkersMailboxInputs(t *testing.T)   { runE2EWorkers(t, "mailbox-inputs") }
func TestE2EWorkersMailboxRecovery(t *testing.T) { runE2EWorkers(t, "mailbox-recovery") }
func TestE2EWorkersMessaging(t *testing.T)       { runE2EWorkers(t, "messaging") }
func TestE2EWorkersGoalsAndRestart(t *testing.T) { runE2EWorkers(t, "goals-restart") }

func runE2EWorkers(t *testing.T, group string) {
	configureWorkerTestRuntime(t)
	run := func(owner, name string, test func(*testing.T)) {
		if group == owner {
			t.Run(name, test)
		}
	}
	requests := make(chan string, 32)
	stopProvider := make(chan struct{})
	var spawnOnce, blockOnce, goalOnce, slashBusyOnce, goalAPIOnce, deleteOnce, nestedOnce, nestedChildOnce, siblingSetupOnce, siblingSendOnce, siblingPromptOnce, siblingAliasOnce atomic.Bool
	var goalMailboxSetupOnce, goalMailboxBlockOnce, legacyInboxReadOnce, shutdownBlockOnce, unreadReadOnce, directKernelOnce, correlatedReadOnce, markerReadOnce, inFlightBlockOnce, autonomousSetupOnce, autonomousWakeOnce atomic.Bool
	inFlightBlocked := make(chan struct{}, 1)
	autonomousWakeBlocked := make(chan struct{}, 1)
	autonomousWakeRelease := make(chan struct{})
	var releaseAutonomousWake sync.Once
	defer releaseAutonomousWake.Do(func() { close(autonomousWakeRelease) })
	var directKernelFIFO, autonomousFIFO, pythonTaskFIFO, noticeFIFO atomic.Value
	var pythonTaskOnce, noticeSpawnOnce, noticeShellOnce atomic.Bool
	shutdownBlocked := make(chan struct{}, 1)
	goalMailboxBlocked := make(chan struct{}, 1)
	goalMailboxRelease := make(chan struct{})
	var releaseGoalMailbox sync.Once
	defer releaseGoalMailbox.Do(func() { close(goalMailboxRelease) })
	deleteChildStarted := make(chan struct{}, 1)
	releaseDeleteChild := make(chan struct{})
	nestedChildStarted := make(chan struct{}, 1)
	nestedGrandchildStarted := make(chan struct{}, 1)
	releaseNested := make(chan struct{})
	var goalAPITarget, goalFIFO atomic.Value
	var goalBashOnce atomic.Bool
	goalChildStarted := make(chan struct{}, 1)
	releaseGoalChild := make(chan struct{})
	var releaseGoal sync.Once
	defer releaseGoal.Do(func() { close(releaseGoalChild) })
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		select {
		case requests <- string(body):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(string(body), "BLOCK_PARENT_TURN") && blockOnce.CompareAndSwap(false, true) {
			select {
			case <-r.Context().Done():
			case <-stopProvider:
			}
			return
		}
		if strings.Contains(string(body), "NESTED_GRANDCHILD_BLOCK") && !strings.Contains(string(body), "NESTED_CHILD_SPAWN") {
			nestedGrandchildStarted <- struct{}{}
			select {
			case <-releaseNested:
			case <-r.Context().Done():
			}
			return
		}
		if strings.Contains(string(body), "NESTED_CHILD_BLOCK") {
			nestedChildStarted <- struct{}{}
			select {
			case <-releaseNested:
			case <-r.Context().Done():
			}
			return
		}
		if strings.Contains(string(body), "NESTED_CHILD_SPAWN") && !strings.Contains(string(body), "NESTED_PARENT_SPAWN") && nestedChildOnce.CompareAndSwap(false, true) {
			code := `child = await rlm.spawn("NESTED_GRANDCHILD_BLOCK", name="nested-grandchild", model="openai/text")`
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_nested_grandchild", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "NESTED_PARENT_SPAWN") && nestedOnce.CompareAndSwap(false, true) {
			code := `child = await rlm.spawn("NESTED_CHILD_SPAWN", name="nested-child", model="openai/text")`
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_nested_child", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "DELETE_CHILD_BLOCK") && !strings.Contains(string(body), "DELETE_SPAWN_FIXTURE") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": ready\n\n")
			w.(http.Flusher).Flush()
			deleteChildStarted <- struct{}{}
			select {
			case <-releaseDeleteChild:
			case <-r.Context().Done():
			}
			return
		}
		if strings.Contains(string(body), "DELETE_SPAWN_FIXTURE") && deleteOnce.CompareAndSwap(false, true) {
			code := `child = await rlm.spawn("DELETE_CHILD_BLOCK", name="delete-child", model="openai/text")`
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_delete_spawn", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "GOAL_CHILD_BLOCK") && !strings.Contains(string(body), "GOAL_SPAWN_FIXTURE") && goalBashOnce.CompareAndSwap(false, true) {
			goalChildStarted <- struct{}{}
			select {
			case <-releaseGoalChild:
			case <-r.Context().Done():
				return
			}
			code := fmt.Sprintf("h = bash(%q)\nawait rlm.end_turn()", "cat "+goalFIFO.Load().(string))
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "goal_bash", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "SHUTDOWN_MAILBOX_BLOCK") && shutdownBlockOnce.CompareAndSwap(false, true) {
			shutdownBlocked <- struct{}{}
			<-r.Context().Done()
			return
		}
		if strings.Contains(string(body), "AUTONOMOUS_HELD_FIFO") && strings.Contains(string(body), "1 new message (bash-done)") && autonomousWakeOnce.CompareAndSwap(false, true) {
			autonomousWakeBlocked <- struct{}{}
			select {
			case <-autonomousWakeRelease:
			case <-r.Context().Done():
				return
			}
		}
		if strings.Contains(string(body), "AUTONOMOUS_HELD_SETUP") && autonomousSetupOnce.CompareAndSwap(false, true) {
			code := fmt.Sprintf("h = bash(%q)", "cat "+autonomousFIFO.Load().(string))
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "autonomous_bash", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "INFLIGHT_KILL_SETUP") && inFlightBlockOnce.CompareAndSwap(false, true) {
			inFlightBlocked <- struct{}{}
			<-r.Context().Done()
			return
		}
		if strings.Contains(string(body), "CHILD_MARKER_READ") && markerReadOnce.CompareAndSwap(false, true) {
			args, _ := json.Marshal(map[string]any{"code": `print(await rlm.inbox.read())`})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "marker_read", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "TWO_CALL_INBOX_READ") && correlatedReadOnce.CompareAndSwap(false, true) {
			first, _ := json.Marshal(map[string]any{"code": `print("first call")`})
			second, _ := json.Marshal(map[string]any{"code": `print(await rlm.inbox.read())`})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{
				map[string]any{"index": 0, "id": "read_first", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(first)}},
				map[string]any{"index": 1, "id": "read_second", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(second)}},
			}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "PYTHON_TASK_SETUP") && pythonTaskOnce.CompareAndSwap(false, true) {
			code := fmt.Sprintf("import asyncio\nwaiting = asyncio.create_task(asyncio.to_thread(lambda: open(%q).read()))", pythonTaskFIFO.Load().(string))
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_python_task", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "NOTICE_CHILD_SHELL") && !strings.Contains(string(body), "NOTICE_PARENT_SPAWN") && noticeShellOnce.CompareAndSwap(false, true) {
			code := fmt.Sprintf("h = bash(%q, persistent=True)\nawait rlm.end_turn()", "cat "+noticeFIFO.Load().(string))
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_notice_shell", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "NOTICE_PARENT_SPAWN") && noticeSpawnOnce.CompareAndSwap(false, true) {
			code := `child = await rlm.spawn("NOTICE_CHILD_READY", name="notice-child", model="openai/text")`
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_notice_spawn", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "DIRECT_KERNEL_SETUP") && directKernelOnce.CompareAndSwap(false, true) {
			code := fmt.Sprintf("h = bash(%q)", "cat "+directKernelFIFO.Load().(string))
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_direct_kernel", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "UNREAD_AFTER_RESTART") && unreadReadOnce.CompareAndSwap(false, true) {
			args, _ := json.Marshal(map[string]any{"code": `print(await rlm.inbox.read())`})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_unread_inbox", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "LEGACY_QUEUE_PENDING") && legacyInboxReadOnce.CompareAndSwap(false, true) {
			args, _ := json.Marshal(map[string]any{"code": `print(await rlm.inbox.read())`})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_legacy_inbox", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "GOAL_MAILBOX_SETUP") && goalMailboxSetupOnce.CompareAndSwap(false, true) {
			args, _ := json.Marshal(map[string]any{"code": `await goal.create("GOAL_MAILBOX_OBJECTIVE")`})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_goal_mailbox", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "GOAL_MAILBOX_SETUP") && goalMailboxBlockOnce.CompareAndSwap(false, true) {
			goalMailboxBlocked <- struct{}{}
			select {
			case <-goalMailboxRelease:
			case <-r.Context().Done():
				return
			}
		}
		if strings.Contains(string(body), "PYTHON_GOAL_API_FIXTURE") && goalAPIOnce.CompareAndSwap(false, true) {
			target := goalAPITarget.Load().(string)
			code := fmt.Sprintf(`
await goal.create("PYTHON_GOAL_INITIAL")
assert (await goal.get())["goal"]["status"] == "active"
await goal.pause()
assert (await goal.get())["goal"]["status"] == "paused"
await goal.update(objective="PYTHON_GOAL_UPDATED")
assert (await goal.get())["goal"]["objective"] == "PYTHON_GOAL_UPDATED"
await goal.resume()
assert (await goal.get())["goal"]["status"] == "active"
await goal.pause(session=%q)
assert (await goal.get(session=%q))["goal"]["status"] == "paused"
await goal.complete()
assert (await goal.get())["goal"]["status"] == "complete"
print("PYGOAL" + "SUCCESS")
`, target, target)
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_goal_api", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "GOAL_SPAWN_FIXTURE") && goalOnce.CompareAndSwap(false, true) {
			code := `await goal.create("GOAL_OBJECTIVE_FIXTURE"); child = await rlm.spawn("GOAL_CHILD_BLOCK", name="goal-child", model="openai/text")`
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_goal", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "SLASH_GOAL_BUSY") && slashBusyOnce.CompareAndSwap(false, true) {
			args, _ := json.Marshal(map[string]any{"code": "import asyncio\nawait asyncio.sleep(3)"})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_busy", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "PASSIVE_SIBLING_SETUP") && siblingSetupOnce.CompareAndSwap(false, true) {
			code := `await rlm.spawn("SIBLING_IDLE_1", name="sib-first", model="openai/text"); await rlm.spawn("SIBLING_IDLE_2", name="sib-second", model="openai/text")`
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_siblings", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		const aliasPrefix = "SIBLING_SEND_ALIAS_FIXTURE:"
		if index := strings.Index(string(body), aliasPrefix); index >= 0 && siblingAliasOnce.CompareAndSwap(false, true) {
			value := string(body)[index+len(aliasPrefix):]
			end := strings.IndexFunc(value, func(r rune) bool {
				return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-')
			})
			if end >= 0 {
				value = value[:end]
			}
			code := fmt.Sprintf(`await agent_message.send("OLD_ID_DELIVERED", receiver_role="sibling", receiver_name=%q, priority="high")`, value)
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_sibling_alias", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "SIBLING_SESSION_PROMPT_FIXTURE") && siblingPromptOnce.CompareAndSwap(false, true) {
			code := `await rlm.session.prompt("sib-second", "SESSION_NAME_DELIVERED")`
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_sibling_prompt", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "SIBLING_SEND_FIXTURE") && siblingSendOnce.CompareAndSwap(false, true) {
			code := `await agent_message.send("PASSIVE_SIBLING_DELIVERED", receiver_role="sibling", receiver_name="sib-second", priority="high")`
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_sibling_send", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		if strings.Contains(string(body), "SPAWN_FIXTURE_CHILD") && spawnOnce.CompareAndSwap(false, true) {
			code := `child = await rlm.spawn("CHILD_PROMPT_FIXTURE", name="spawned-child", model="openai/text")`
			args, _ := json.Marshal(map[string]any{"code": code})
			event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_1", "type": "function", "function": map[string]any{"name": "python_repl", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
			return
		}
		text := "fixture reply"
		if strings.Contains(string(body), "WORKFLOW_RECOVERY_CHILD") {
			text = `{"ok":"yes"}`
		}
		if strings.Contains(string(body), "CHILD_PROMPT_FIXTURE") && !strings.Contains(string(body), "SPAWN_FIXTURE_CHILD") {
			text = "CHILD_FINISHED_TEXT"
		}
		event, _ := json.Marshal(map[string]any{"id": "fixture", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": text}, "finish_reason": "stop"}}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
	}))
	t.Cleanup(provider.Close)
	// Runs before provider.Close (cleanups are last-in, first-out) so blocked handlers return.
	t.Cleanup(func() { close(stopProvider) })
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	socket := filepath.Join(dir, "d.sock")
	models := fmt.Sprintf(`{"providers":{"openai":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"text","name":"Text"}]}}}`, provider.URL+"/v1")
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEEHIVE_MODEL_PROVIDER", "openai")
	t.Setenv("BEEHIVE_MODEL", "text")
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: socket})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- supervisor.Run(ctx) }()
	stop := func() {
		supervisor.shuttingDown.Store(true)
		for _, w := range supervisor.registry.List() {
			w.mu.Lock()
			owned := w.ownedProcess
			w.mu.Unlock()
			if owned != nil {
				_ = owned.child.Kill()
				if process, ok := owned.child.Child.(*operatingSystemWorker); ok {
					<-process.Done()
				}
			} // Workers adopted after a graceful restart are not child processes of this supervisor.
			if pid := w.DescriptorSnapshot().PID; owned == nil && pid != 0 {
				_ = syscall.Kill(int(pid), syscall.SIGKILL)
				for {
					if alive, err := IsProcessAlive(uint32(pid)); err != nil || !alive {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		}
		cancel()
		<-done
	}
	t.Cleanup(func() {
		stop()
		killTestWorkers()
		// Kernels of killed workers may still be exiting; remove the tree once they stop writing.
		deadline := time.Now().Add(5 * time.Second)
		for os.RemoveAll(dir) != nil && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
	})
	var conn net.Conn
	deadline := time.After(10 * time.Second)
	for conn == nil {
		conn, err = net.Dial("unix", socket)
		if err != nil {
			select {
			case <-deadline:
				t.Fatal(err)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	f := e2eFixture{t: t, conn: conn, enc: json.NewEncoder(conn), dec: json.NewDecoder(conn), requests: requests, cancel: cancel, done: done, supervisor: supervisor}
	var hello map[string]any
	if err := f.dec.Decode(&hello); err != nil {
		t.Fatal(err)
	}
	readTranscript := func(id string) ([]byte, error) {
		store, err := core.TranscriptsForHome(dir)
		if err != nil {
			return nil, err
		}
		header, err := store.Header(context.Background(), core.SessionIDFromRef(id))
		if err != nil {
			return nil, err
		}
		lines, _, err := store.Lines(context.Background(), core.SessionIDFromRef(id), 0)
		if err != nil {
			return nil, err
		}
		return []byte(strings.Join(append([]string{header}, lines...), "\n") + "\n"), nil
	}
	clearJournal := func(path string) error {
		database, key, err := openJournalDB(dir, path)
		if err != nil {
			return err
		}
		if _, err := database.Exec(`DELETE FROM journals_recovery WHERE journal = ?`, key); err != nil {
			return err
		}
		_, err = database.Exec(`DELETE FROM journals_snapshots WHERE journal = ?`, key)
		return err
	}
	openMailbox := func(id string) (*core.Mailbox, error) {
		database, err := db.OpenHome(dir)
		if err != nil {
			return nil, err
		}
		return core.OpenMailboxDB(database, id)
	}
	create := func(name string, parent map[string]any) map[string]any {
		config := map[string]any{"cwd": dir, "provider": "openai", "model": "text"}
		command := map[string]any{"type": "create", "name": name, "config": config}
		if parent != nil {
			parentID := parent["sessionId"].(string)
			childDir, err := core.RlmChildSessionDir(dir, &parentID, name)
			if err != nil {
				t.Fatal(err)
			}
			config["sessionDir"] = childDir
			config["parentSessionPath"] = parent["sessionFile"]
			config["rlmDepth"] = 1
			command["runtimeMetadata"] = map[string]any{"kind": "subagent", "rlmChildId": name, "parentActiveSessionId": parent["activeSessionId"], "parentSessionId": parent["sessionId"], "parentSessionFile": parent["sessionFile"]}
		}
		row := f.command(command)
		data, ok := row["data"].(map[string]any)
		if !ok {
			t.Fatal(row)
		}
		if parent != nil && data["runtimeKind"] != "subagent" {
			t.Fatalf("child identity: %#v", data)
		}
		return data
	}
	parent := create("parent", nil)
	children := []map[string]any{create("child-a", parent), create("child-b", parent)}
	id := func(row map[string]any) string { return row["activeSessionId"].(string) }
	for _, row := range append([]map[string]any{parent}, children...) {
		marker := "initial-" + id(row)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(row), "message": marker})
		if body := nextRequestWith(t, requests, marker); body == "" {
			t.Fatal("no initial model request")
		}
	}
	for i, child := range children {
		for _, pair := range [][2]map[string]any{{child, parent}, {parent, child}} {
			marker := fmt.Sprintf("message-%d-%s", i, id(pair[0]))
			f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(pair[0]), "targetActiveSessionId": id(pair[1]), "message": marker, "priority": "default"})
			body := nextRequestWith(t, requests, marker)
			if body == "" {
				t.Fatalf("no model request for %s", marker)
			}
			if count := strings.Count(body, marker); count != 1 {
				t.Errorf("message %s appears %d times in its request", marker, count)
			}
		}
	}
	invalidID := "invalid-mode"
	invalidCommand := map[string]any{"type": "send_message", "targetActiveSessionId": id(children[0]), "message": "invalid mode", "deliveryMode": ""}
	if err := f.enc.Encode(map[string]any{"type": "command", "id": invalidID, "protocol": map[string]any{"name": "beehive.daemon", "version": 7}, "command": invalidCommand}); err != nil {
		t.Fatal(err)
	}
	for {
		var response map[string]any
		if err := f.dec.Decode(&response); err != nil {
			t.Fatal(err)
		}
		if response["id"] == invalidID {
			if response["success"] == true {
				t.Fatalf("empty delivery mode was accepted: %#v", response)
			}
			break
		}
	}
	// Automatic child notices omit the priority; the supervisor once forwarded it as null and the
	// worker rejected every such message.
	f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(children[0]), "targetActiveSessionId": id(parent), "message": "NO_PRIORITY_MARKER"})
	if nextRequestWith(t, requests, "NO_PRIORITY_MARKER") == "" {
		t.Fatal("message without a priority never reached the parent")
	}
	// restartAfter stops the daemon with shutdown, then starts a fresh one on the same state.
	restartAfterPrepared := func(t *testing.T, shutdown func(), prepare func(*Supervisor)) {
		_ = f.conn.Close()
		shutdown()
		supervisor, err = NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: socket})
		if err != nil {
			t.Fatal(err)
		}
		if prepare != nil {
			prepare(supervisor)
		}
		ctx, cancel = context.WithCancel(context.Background())
		done = make(chan error, 1)
		go func() { done <- supervisor.Run(ctx) }()
		var next net.Conn
		deadline := time.After(10 * time.Second)
		for next == nil {
			next, err = net.Dial("unix", socket)
			if err != nil {
				select {
				case <-deadline:
					t.Fatal(err)
				case <-time.After(10 * time.Millisecond):
				}
			}
		}
		_ = next.SetDeadline(time.Now().Add(60 * time.Second))
		f.conn = next
		f.enc = json.NewEncoder(next)
		f.dec = json.NewDecoder(next)
		var hello map[string]any
		if err := f.dec.Decode(&hello); err != nil {
			t.Fatal(err)
		}
	}
	restartAfter := func(t *testing.T, shutdown func()) { restartAfterPrepared(t, shutdown, nil) }
	restart := func(t *testing.T) { restartAfter(t, stop) }
	// graceful leaves workers running, as a real restart does; the next stop kills them.
	graceful := func() {
		cancel()
		<-done
	}
	reopen := func(path string) map[string]any {
		row := f.command(map[string]any{"type": "create", "sessionPath": path, "config": map[string]any{"provider": "openai", "model": "text"}})
		return row["data"].(map[string]any)
	}
	f.t = t
	run("mailbox-recovery", "inflight turn survives kill without queue snapshot", func(t *testing.T) {
		f.t = t
		session := create("inflight-kill", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "INFLIGHT_KILL_SETUP", "admissionId": "inflight-input"})
		select {
		case <-inFlightBlocked:
		case <-time.After(20 * time.Second):
			t.Fatal("turn did not reach model")
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		records, err := ReadLatestWorkerRecords(supervisor.options.AgentDir, descriptor.RecoveryJournalPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(records) != 1 || records[0].InFlight == nil || len(records[0].InFlight.InputIDs) != 1 {
			t.Fatalf("missing in-flight lifecycle record: %+v", records)
		}
		if records[0].InFlight.InputIDs[0] != "supervisor-admission:inflight-input" {
			t.Fatalf("wrong in-flight input: %+v", *records[0].InFlight)
		}
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		for len(requests) > 0 {
			<-requests
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {
			database, key, err := openJournalDB(dir, descriptor.RecoveryJournalPath)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := database.Exec(`DELETE FROM journals_snapshots WHERE journal = ?`, key); err != nil {
				t.Fatal(err)
			}
		})
		reopen(path)
		if nextRequestWith(t, requests, restartContinuationPrompt) == "" {
			t.Fatal("in-flight turn did not resume without queue snapshot")
		}
		store, err := OpenSessionFile(path)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, row := range store.Entries {
			if row.Type == "message" && strings.Contains(string(row.Fields["message"]), "INFLIGHT_KILL_SETUP") {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("original input appeared %d times", count)
		}
	})
	f.t = t
	run("mailbox-recovery", "shutdown continuation survives without queue snapshot", func(t *testing.T) {
		f.t = t
		session := create("shutdown-mailbox", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "SHUTDOWN_MAILBOX_BLOCK"})
		select {
		case <-shutdownBlocked:
		case <-time.After(20 * time.Second):
			t.Fatal("turn did not start")
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		response, err := supervisor.routeCommandTyped(context.Background(), worker, "shutdown", json.RawMessage(`{"daemonShutdown":true}`), 30*time.Second, SupervisorInternal)
		if err != nil || !response.Success {
			t.Fatalf("shutdown response=%+v err=%v", response, err)
		}
		mailbox, err := openMailbox(path)
		if err != nil {
			t.Fatal(err)
		}
		var pendingRestart bool
		for _, input := range mailbox.Pending() {
			if strings.Contains(string(input.Message), restartContinuationPrompt) {
				pendingRestart = true
			}
		}
		if !pendingRestart {
			t.Fatalf("shutdown did not save restart continuation: %+v", mailbox.Pending())
		}
		if err := mailbox.Close(); err != nil {
			t.Fatal(err)
		}
		for len(requests) > 0 {
			<-requests
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {
			if err := clearJournal(descriptor.RecoveryJournalPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
		reopen(path)
		if nextRequestWith(t, requests, restartContinuationPrompt) == "" {
			t.Fatal("restart continuation did not reach model without the queue snapshot")
		}
	})
	f.t = t
	run("mailbox-inputs", "inbox read follows the correct tool call", func(t *testing.T) {
		f.t = t
		sender := create("correlation-sender", nil)
		receiver := create("correlation-receiver", nil)
		active, path := id(receiver), receiver["sessionFile"].(string)
		f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(sender), "targetActiveSessionId": active, "messageId": "correlated-message", "message": "CORRELATED_INBOX_BODY"})
		if nextRequestWith(t, requests, "CORRELATED_INBOX_BODY") == "" {
			t.Fatal("inbox wake not delivered")
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "TWO_CALL_INBOX_READ"})
		store, err := OpenSessionFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var first, second []string
		var seenFirst, seenSecond bool
		for _, row := range store.Entries {
			if row.Type != "message" {
				continue
			}
			var message struct {
				Role       string `json:"role"`
				ToolCallID string `json:"toolCallId"`
			}
			if json.Unmarshal(row.Fields["message"], &message) != nil || message.Role != "toolResult" {
				continue
			}
			switch message.ToolCallID {
			case "read_first":
				seenFirst = true
				_ = json.Unmarshal(row.Fields["inputIds"], &first)
			case "read_second":
				seenSecond = true
				_ = json.Unmarshal(row.Fields["inputIds"], &second)
			}
		}
		if !seenFirst || !seenSecond || len(first) != 0 || len(second) != 1 || second[0] != "correlated-message" {
			t.Fatalf("incorrect read attribution: first=%v (%t) second=%v (%t)", first, seenFirst, second, seenSecond)
		}
	})
	f.t = t
	run("mailbox-inputs", "notified unread inbox survives worker kill", func(t *testing.T) {
		f.t = t
		sender := create("unread-sender", nil)
		receiver := create("unread-receiver", nil)
		active, path := id(receiver), receiver["sessionFile"].(string)
		f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(sender), "targetActiveSessionId": active, "messageId": "unread-message-id", "message": "UNREAD_BODY"})
		if nextRequestWith(t, requests, "UNREAD_BODY") == "" {
			t.Fatal("inbox wake was not delivered")
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "UNREAD_BARRIER"})
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {
			if err := clearJournal(descriptor.RecoveryJournalPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			artifact := core.SessionArtifactDirForLog(path)
			if err := os.Remove(filepath.Join(*artifact, core.InboxJournalFile)); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
		receiver = reopen(path)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(receiver), "message": "UNREAD_AFTER_RESTART"})
		if nextRequestWith(t, requests, "inbox-1 agent-message") == "" {
			t.Fatal("notified unread message was not readable after restart")
		}
		store, err := OpenSessionFile(path)
		if err != nil {
			t.Fatal(err)
		}
		wakes := 0
		for _, row := range store.Entries {
			if row.Type == "custom_message" && strings.Contains(string(row.Fields["content"]), "UNREAD_BODY") && strings.Contains(string(row.Fields["customType"]), "inbox_notice") {
				wakes++
			}
		}
		if wakes != 1 {
			t.Fatalf("inbox wake was delivered %d times", wakes)
		}
		mailbox, err := openMailbox(path)
		if err != nil {
			t.Fatal(err)
		}
		defer mailbox.Close()
		for _, input := range mailbox.Pending() {
			if input.ID == "unread-message-id" {
				t.Fatal("read message remains pending")
			}
		}
	})
	f.t = t
	run("mailbox-inputs", "parked custom rows survive worker kill", func(t *testing.T) {
		f.t = t
		session := create("parked-next-turn", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "restore_next_turn", "activeSessionId": active, "messages": []any{map[string]any{"role": "custom", "customType": "note", "content": "PARKED_ROW_ONE", "display": true, "timestamp": 1}, map[string]any{"role": "custom", "customType": "note", "content": "PARKED_ROW_TWO", "display": true, "timestamp": 2}}})
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {})
		session = reopen(path)
		active = id(session)
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "AFTER_PARKED_RESTART"})
		check := func(body string) {
			t.Helper()
			for _, marker := range []string{"PARKED_ROW_ONE", "PARKED_ROW_TWO"} {
				if strings.Count(body, marker) != 1 {
					t.Fatalf("parked marker %s missing or duplicated: %s", marker, body)
				}
			}
			if strings.Index(body, "PARKED_ROW_ONE") > strings.Index(body, "PARKED_ROW_TWO") {
				t.Fatal("parked rows arrived out of order")
			}
		}
		check(nextRequestWith(t, requests, "AFTER_PARKED_RESTART"))
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": active})
		store, err := OpenSessionFile(path)
		if err != nil {
			t.Fatal(err)
		}
		persisted := 0
		for _, row := range store.Entries {
			if row.Type != "custom_message" || !strings.Contains(string(row.Fields["content"]), "PARKED_ROW_") {
				continue
			}
			var inputID string
			if json.Unmarshal(row.Fields["inputId"], &inputID) != nil || inputID == "" {
				t.Fatalf("parked transcript row has no input ID: %+v", row)
			}
			persisted++
		}
		if persisted != 2 {
			t.Fatalf("persisted parked rows = %d", persisted)
		}
		worker, err = supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor = worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {})
		session = reopen(path)
		active = id(session)
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "AFTER_PARKED_SECOND_RESTART"})
		check(nextRequestWith(t, requests, "AFTER_PARKED_SECOND_RESTART"))
	})
	f.t = t
	run("mailbox-inputs", "suspended mailbox queue survives worker kill", func(t *testing.T) {
		f.t = t
		session := create("suspended-input", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "BLOCK_PARENT_TURN"})
		nextRequestWith(t, requests, "BLOCK_PARENT_TURN")
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "PARKED_MAILBOX_INPUT", "streamingBehavior": "followUp"})
		f.command(map[string]any{"type": "abort", "activeSessionId": active})
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": active})
		queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
		if !strings.Contains(fmt.Sprint(queue["followUp"]), "PARKED_MAILBOX_INPUT") {
			t.Fatalf("queue not parked before restart: %+v", queue)
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {})
		session = reopen(path)
		active = id(session)
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": active})
		queue = f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
		if !strings.Contains(fmt.Sprint(queue["followUp"]), "PARKED_MAILBOX_INPUT") {
			t.Fatalf("suspended input was delivered or lost after restart: %+v", queue)
		}
		f.command(map[string]any{"type": "resume_queue", "activeSessionId": active})
		if body := nextRequestWith(t, requests, "PARKED_MAILBOX_INPUT"); strings.Count(body, "PARKED_MAILBOX_INPUT") != 1 {
			t.Fatalf("wrong resumed delivery: %s", body)
		}
	})
	f.t = t
	run("mailbox-inputs", "cancelled prompt does not replay after worker kill", func(t *testing.T) {
		f.t = t
		session := create("cancel-prompt", nil)
		active, path := id(session), session["sessionFile"].(string)
		blockOnce.Store(false)
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "BLOCK_PARENT_TURN"})
		nextRequestWith(t, requests, "BLOCK_PARENT_TURN")
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		route := func(command string, payload any) DaemonResponse {
			t.Helper()
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			reply, err := supervisor.RouteCommandReady(context.Background(), worker, command, raw, 10*time.Second, SupervisorInternal)
			if err != nil {
				t.Fatal(err)
			}
			response, err := reply.TypedResponse()
			if err != nil {
				t.Fatal(err)
			}
			if !response.Success {
				t.Fatalf("%s failed: %+v", command, response)
			}
			return response
		}
		route("prompt", map[string]any{"message": "CANCELLED_PROMPT_MARKER", "admissionId": "cancelled-admission", "streamingBehavior": "followUp"})
		queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
		if !strings.Contains(fmt.Sprint(queue["followUp"]), "CANCELLED_PROMPT_MARKER") {
			t.Fatalf("prompt not queued: %+v", queue)
		}
		route("cancel_prompt_admission", map[string]any{"admissionId": "cancelled-admission", "cancelOwned": true})
		queue = f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
		if strings.Contains(fmt.Sprint(queue["followUp"]), "CANCELLED_PROMPT_MARKER") {
			t.Fatalf("cancelled prompt remains queued: %+v", queue)
		}
		f.command(map[string]any{"type": "abort", "activeSessionId": active})
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": active})
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {})
		session = reopen(path)
		active = id(session)
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "CANCELLED_PROMPT_BARRIER", "streamingBehavior": "followUp"})
		body := nextRequestWith(t, requests, "CANCELLED_PROMPT_BARRIER")
		if strings.Contains(body, "CANCELLED_PROMPT_MARKER") {
			t.Fatal("cancelled prompt replayed after restart")
		}
	})
	run("mailbox-inputs", "steer and follow up survive worker kill", func(t *testing.T) {
		f.t = t
		session := create("queue-lanes", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "BLOCK_PARENT_TURN"})
		nextRequestWith(t, requests, "BLOCK_PARENT_TURN")
		f.command(map[string]any{"type": "steer", "activeSessionId": active, "message": "STEER_RESTART_MARKER", "admissionId": "steer-restart"})
		f.command(map[string]any{"type": "follow_up", "activeSessionId": active, "message": "FOLLOW_RESTART_MARKER", "admissionId": "follow-restart"})
		f.command(map[string]any{"type": "abort", "activeSessionId": active})
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": active})
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {})
		session = reopen(path)
		active = id(session)
		queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
		if !strings.Contains(fmt.Sprint(queue["steering"]), "STEER_RESTART_MARKER") || !strings.Contains(fmt.Sprint(queue["followUp"]), "FOLLOW_RESTART_MARKER") {
			t.Fatalf("queue lanes after restart: %+v", queue)
		}
		f.command(map[string]any{"type": "resume_queue", "activeSessionId": active})
		body := nextRequestWith(t, requests, "STEER_RESTART_MARKER")
		if strings.Count(body, "STEER_RESTART_MARKER") != 1 {
			t.Fatalf("steering delivery: %s", body)
		}
		if !strings.Contains(body, "FOLLOW_RESTART_MARKER") {
			body = nextRequestWith(t, requests, "FOLLOW_RESTART_MARKER")
		}
		if strings.Count(body, "FOLLOW_RESTART_MARKER") != 1 {
			t.Fatalf("follow-up delivery: %s", body)
		}
	})

	run("mailbox-recovery", "workflow continuation survives worker kill", func(t *testing.T) {
		definition := core.Workflow{Version: 1, Model: "openai/text", Prompt: "WORKFLOW_RECOVERY_CHILD", InputFields: core.Fields{}, OutputFields: core.Fields{"ok": {Kind: core.FieldString, Required: true}}}
		if err := core.CreateWorkflow(dir, "workflow-recovery", definition); err != nil {
			t.Fatal(err)
		}
		f.t = t
		session := create("workflow-mailbox", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "workflow-mailbox"})
		response := f.command(map[string]any{"type": "run_workflow", "activeSessionId": active, "name": "workflow-recovery", "input": map[string]any{}, "continueTurn": true})
		runID := response["data"].(map[string]any)["runId"].(string)
		deadline := time.NewTimer(30 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case <-deadline.C:
				t.Fatal("workflow did not complete")
			default:
			}
			status := f.command(map[string]any{"type": "get_workflow_run", "activeSessionId": active, "runId": runID})["data"].(map[string]any)
			if status["state"] == "failed" {
				t.Fatalf("workflow failed: %+v", status)
			}
			if status["state"] == "completed" {
				break
			}
		}
		mailbox, err := openMailbox(path)
		if err != nil {
			t.Fatal(err)
		}
		pending := mailbox.Pending()
		if len(pending) != 1 || pending[0].ID != "workflow:"+runID || pending[0].Kind != "queue" {
			t.Fatalf("workflow continuation not durable: %+v", pending)
		}
		if err := mailbox.Close(); err != nil {
			t.Fatal(err)
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {
			if err := clearJournal(descriptor.RecoveryJournalPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
		session = reopen(path)
		active = id(session)
		if nextRequestWith(t, requests, "Continue from the updated self.session state") == "" {
			t.Fatal("workflow continuation did not reach the model")
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "WORKFLOW_RECOVERY_BARRIER"})
		saved, err := OpenSessionFile(path)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, message := range saved.UserMessagesForForking() {
			if strings.Contains(string(message), "Continue from the updated self.session state") {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("workflow continuation delivered %d times", count)
		}
	})
	run("mailbox-recovery", "goal continuation survives worker kill", func(t *testing.T) {
		f.t = t
		defer releaseGoalMailbox.Do(func() { close(goalMailboxRelease) })
		session := create("goal-mailbox", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "GOAL_MAILBOX_SETUP"})
		select {
		case <-goalMailboxBlocked:
		case <-time.After(20 * time.Second):
			t.Fatal("goal setup did not reach the model boundary")
		}
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "goal-mailbox"})
		releaseGoalMailbox.Do(func() { close(goalMailboxRelease) })
		deadline := time.NewTimer(20 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case <-deadline.C:
				t.Fatal("goal continuation was not queued")
			default:
			}
			queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
			if len(queue["followUp"].([]any)) > 0 {
				break
			}
		}
		mailbox, err := openMailbox(path)
		if err != nil {
			t.Fatal(err)
		}
		pending := mailbox.Pending()
		if len(pending) != 1 || pending[0].Kind != "queue" {
			t.Fatalf("goal continuation not in mailbox: %+v", pending)
		}
		inputID := pending[0].ID
		if err := mailbox.Close(); err != nil {
			t.Fatal(err)
		}
		for len(requests) > 0 {
			<-requests
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {
			if err := clearJournal(descriptor.RecoveryJournalPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
		session = reopen(path)
		if nextRequestWith(t, requests, "Continue the full goal across turns.") == "" {
			t.Fatal("goal continuation did not reach the model after restart")
		}
		settleDeadline := time.NewTimer(20 * time.Second)
		defer settleDeadline.Stop()
		for {
			select {
			case <-settleDeadline.C:
				t.Fatal("goal continuation was not marked delivered")
			default:
			}
			mailbox, err := openMailbox(path)
			if err != nil {
				t.Fatal(err)
			}
			delivered := mailbox.Has(inputID)
			for _, input := range mailbox.Pending() {
				if input.ID == inputID {
					delivered = false
				}
			}
			if err := mailbox.Close(); err != nil {
				t.Fatal(err)
			}
			if delivered {
				break
			}
		}
		mailbox, err = openMailbox(path)
		if err != nil {
			t.Fatal(err)
		}
		defer mailbox.Close()
		for _, input := range mailbox.Pending() {
			if input.ID == inputID {
				t.Fatal("delivered goal continuation remains pending")
			}
		}
		if !mailbox.Has(inputID) || mailbox.Withdrawn(inputID) {
			t.Fatal("goal continuation was not marked delivered")
		}
	})
	f.t = t
	run("mailbox-inputs", "held autonomous continuation survives worker kill", func(t *testing.T) {
		f.t = t
		fifo := filepath.Join(dir, "AUTONOMOUS_HELD_FIFO")
		if err := syscall.Mkfifo(fifo, 0600); err != nil {
			t.Fatal(err)
		}
		autonomousFIFO.Store(fifo)
		session := create("autonomous-mailbox", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "/autonomous on --max-continuations 1"})
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "AUTONOMOUS_HELD_SETUP"})
		defer releaseAutonomousWake.Do(func() { close(autonomousWakeRelease) })
		written := make(chan error, 1)
		go func() {
			file, err := os.OpenFile(fifo, os.O_WRONLY, 0)
			if err == nil {
				_, err = file.WriteString("done\n")
				if closeErr := file.Close(); err == nil {
					err = closeErr
				}
			}
			written <- err
		}()
		select {
		case err := <-written:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("background command did not open fifo")
		}
		select {
		case <-autonomousWakeBlocked:
		case <-time.After(20 * time.Second):
			t.Fatal("bash completion did not reach model")
		}
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "autonomous-mailbox"})
		releaseAutonomousWake.Do(func() { close(autonomousWakeRelease) })
		deadline := time.NewTimer(20 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case <-deadline.C:
				t.Fatal("autonomous continuation was not queued")
			default:
			}
			queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
			if strings.Contains(fmt.Sprint(queue["followUp"]), "autonomous-continuation") {
				break
			}
		}
		mailbox, err := openMailbox(path)
		if err != nil {
			t.Fatal(err)
		}
		var inputID string
		for _, input := range mailbox.Pending() {
			if input.Kind == "queue" && strings.Contains(string(input.Message), AutonomousQueueKey) {
				inputID = input.ID
			}
		}
		if inputID == "" {
			t.Fatal("autonomous continuation was not saved in mailbox")
		}
		if err := mailbox.Close(); err != nil {
			t.Fatal(err)
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		for len(requests) > 0 {
			<-requests
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {
			if err := clearJournal(descriptor.RecoveryJournalPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
		reopen(path)
		if nextRequestWith(t, requests, "[autonomous-continuation]") == "" {
			t.Fatal("autonomous continuation was not recovered")
		}
		store, err := OpenSessionFile(path)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, row := range store.Entries {
			var id string
			_ = json.Unmarshal(row.Fields["inputId"], &id)
			if id == inputID {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("autonomous input appeared %d times", count)
		}
	})
	f.t = t
	run("mailbox-inputs", "finished python task wakes an idle session", func(t *testing.T) {
		f.t = t
		fifo := filepath.Join(dir, "PYTHON_TASK_FIFO")
		if err := syscall.Mkfifo(fifo, 0600); err != nil {
			t.Fatal(err)
		}
		pythonTaskFIFO.Store(fifo)
		active := id(create("python-task", nil))
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "PYTHON_TASK_SETUP"})
		for len(requests) > 0 {
			<-requests
		}
		if err := os.WriteFile(fifo, []byte("done\n"), 0600); err != nil {
			t.Fatal(err)
		}
		// The system prompt names [task-done], so match the wake itself.
		if nextRequestWith(t, requests, "1 new message (task-done)") == "" {
			t.Fatal("finished python task did not wake the session")
		}
	})
	f.t = t
	run("mailbox-inputs", "child waiting on a persistent shell sends no turn-end notice", func(t *testing.T) {
		f.t = t
		fifo := filepath.Join(dir, "NOTICE_CHILD_FIFO")
		if err := syscall.Mkfifo(fifo, 0600); err != nil {
			t.Fatal(err)
		}
		noticeFIFO.Store(fifo)
		parent := id(create("notice-parent", nil))
		for len(requests) > 0 {
			<-requests
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": parent, "message": "NOTICE_PARENT_SPAWN"})
		roster := f.command(map[string]any{"type": "get_rlm_children", "activeSessionId": parent})["data"].(map[string]any)
		child := roster["children"].([]any)[0].(map[string]any)["active_session_id"]
		// The spawn task's own turn never sends the notice; a later turn does.
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": child})
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": child, "message": "NOTICE_CHILD_SHELL"})
		// Opening the pipe succeeds once the child's shell is reading it.
		deadline := time.Now().Add(20 * time.Second)
		writer, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		for errors.Is(err, syscall.ENXIO) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			writer, err = os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Close()
		if nextRequestWith(t, requests, "Automatic child turn-end notice") != "" {
			t.Fatal("parent was told the child finished while its shell was still running")
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if nextRequestWith(t, requests, "Automatic child turn-end notice") == "" {
			t.Fatal("parent was not told after the child's shell finished")
		}
	})
	f.t = t
	run("mailbox-inputs", "direct kernel notice survives worker kill", func(t *testing.T) {
		f.t = t
		settings := filepath.Join(dir, "settings.json")
		previous, readErr := os.ReadFile(settings)
		if readErr != nil && !os.IsNotExist(readErr) {
			t.Fatal(readErr)
		}
		if err := os.WriteFile(settings, []byte(`{"agentInbox":{"enabled":false}}`), 0600); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if readErr == nil {
				_ = os.WriteFile(settings, previous, 0600)
			} else {
				_ = os.Remove(settings)
			}
		}()
		fifo := filepath.Join(dir, "DIRECT_KERNEL_FIFO")
		if err := syscall.Mkfifo(fifo, 0600); err != nil {
			t.Fatal(err)
		}
		directKernelFIFO.Store(fifo)
		session := create("direct-kernel", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "DIRECT_KERNEL_SETUP"})
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "direct-kernel"})
		written := make(chan error, 1)
		go func() {
			file, err := os.OpenFile(fifo, os.O_WRONLY, 0)
			if err == nil {
				_, err = file.WriteString("done\n")
				if closeErr := file.Close(); err == nil {
					err = closeErr
				}
			}
			written <- err
		}()
		select {
		case err := <-written:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("background command did not open fifo")
		}
		deadline := time.NewTimer(20 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case <-deadline.C:
				t.Fatal("kernel completion was not queued")
			default:
			}
			queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
			if len(queue["steering"].([]any)) > 0 {
				break
			}
		}
		mailbox, err := openMailbox(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(mailbox.Pending()) != 1 || mailbox.Pending()[0].Kind != "queue" {
			t.Fatalf("kernel notice not in mailbox: %+v", mailbox.Pending())
		}
		if err := mailbox.Close(); err != nil {
			t.Fatal(err)
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		for len(requests) > 0 {
			<-requests
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {
			if err := clearJournal(descriptor.RecoveryJournalPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
		reopen(path)
		if nextRequestWith(t, requests, "DIRECT_KERNEL_FIFO") == "" {
			t.Fatal("kernel notice was not recovered after worker kill")
		}
	})
	f.t = t
	run("mailbox-recovery", "direct scheduled heartbeat survives worker kill", func(t *testing.T) {
		f.t = t
		settings := filepath.Join(dir, "settings.json")
		previous, readErr := os.ReadFile(settings)
		if readErr != nil && !os.IsNotExist(readErr) {
			t.Fatal(readErr)
		}
		if err := os.WriteFile(settings, []byte(`{"agentInbox":{"enabled":false}}`), 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if readErr == nil {
				_ = os.WriteFile(settings, previous, 0600)
			} else {
				_ = os.Remove(settings)
			}
		})
		session := create("direct-scheduled-mailbox", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "direct-scheduled"})
		eventConn, err := net.Dial("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		defer eventConn.Close()
		events := make(chan struct{}, 16)
		go func() {
			decoder := json.NewDecoder(eventConn)
			for {
				var frame map[string]any
				if decoder.Decode(&frame) != nil {
					return
				}
				if frame["type"] == "heartbeats_changed" {
					select {
					case events <- struct{}{}:
					default:
					}
				}
			}
		}()
		set := f.command(map[string]any{"type": "heartbeat_set", "activeSessionId": active, "schedule": "every 10s", "prompt": "DIRECT_HEARTBEAT_MARKER"})
		job := set["data"].(map[string]any)["heartbeat"].(map[string]any)
		jobID := job["id"].(string)
		firstRun := job["nextRunAt"]
		deadline := time.NewTimer(35 * time.Second)
		defer deadline.Stop()
		claimed := false
		for !claimed {
			select {
			case <-events:
			case <-deadline.C:
				t.Fatal("scheduled heartbeat was not claimed")
			}
			response := f.command(map[string]any{"type": "heartbeats_list"})
			for _, raw := range response["data"].(map[string]any)["heartbeats"].([]any) {
				row := raw.(map[string]any)["job"].(map[string]any)
				if row["id"] == jobID && row["nextRunAt"] != firstRun {
					claimed = true
				}
			}
		}
		for {
			select {
			case <-deadline.C:
				t.Fatal("scheduled heartbeat was not queued")
			default:
			}
			queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
			if len(queue["steering"].([]any)) > 0 {
				break
			}
		}
		mailbox, err := openMailbox(path)
		if err != nil {
			t.Fatal(err)
		}
		pending := mailbox.Pending()
		if len(pending) != 1 || pending[0].Kind != "queue" {
			t.Fatalf("direct scheduled fire not in mailbox: %+v", pending)
		}
		if err := mailbox.Close(); err != nil {
			t.Fatal(err)
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {
			if err := clearJournal(descriptor.RecoveryJournalPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
		session = reopen(path)
		active = id(session)
		if nextRequestWith(t, requests, "DIRECT_HEARTBEAT_MARKER") == "" {
			t.Fatal("direct scheduled fire did not reach the model after restart")
		}
		f.command(map[string]any{"type": "heartbeat_manage", "activeSessionId": active, "jobId": jobID, "action": "pause"})
	})
	f.t = t
	run("mailbox-recovery", "heartbeat mailbox withdrawal survives worker kill", func(t *testing.T) {
		f.t = t
		session := create("heartbeat-mailbox", nil)
		active := id(session)
		path := session["sessionFile"].(string)
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "heartbeat-test"})
		eventConn, err := net.Dial("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		defer eventConn.Close()
		events := make(chan struct{}, 16)
		go func() {
			decoder := json.NewDecoder(eventConn)
			for {
				var frame map[string]any
				if decoder.Decode(&frame) != nil {
					return
				}
				if frame["type"] == "heartbeats_changed" {
					select {
					case events <- struct{}{}:
					default:
					}
				}
			}
		}()
		set := f.command(map[string]any{"type": "heartbeat_set", "activeSessionId": active, "schedule": "every 10s", "prompt": "heartbeat mailbox test"})
		job := set["data"].(map[string]any)["heartbeat"].(map[string]any)
		jobID := job["id"].(string)
		deadline := time.NewTimer(35 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case <-events:
			case <-deadline.C:
				t.Fatal("heartbeat did not fire")
			}
			response := f.command(map[string]any{"type": "heartbeats_list"})
			rows := response["data"].(map[string]any)["heartbeats"].([]any)
			fired := false
			for _, raw := range rows {
				row := raw.(map[string]any)["job"].(map[string]any)
				if row["id"] == jobID {
					if n, ok := row["runCount"].(float64); ok && n > 0 {
						fired = true
					}
				}
			}
			if fired {
				break
			}
		}
		mailbox, err := openMailbox(path)
		if err != nil {
			t.Fatal(err)
		}
		pending := mailbox.Pending()
		if len(pending) != 1 || pending[0].Kind != "inbox" {
			t.Fatalf("heartbeat not in mailbox: %+v", pending)
		}
		inputID := pending[0].ID
		if err := mailbox.Close(); err != nil {
			t.Fatal(err)
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {
			if err := clearJournal(descriptor.RecoveryJournalPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			artifact := core.SessionArtifactDirForLog(path)
			if artifact == nil {
				t.Fatal("session artifact directory unavailable")
			}
			if err := os.Remove(filepath.Join(*artifact, core.InboxJournalFile)); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
		session = reopen(path)
		active = id(session)
		if nextRequestWith(t, requests, "(heartbeat)") == "" {
			queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})
			state := f.command(map[string]any{"type": "get_state", "activeSessionId": active})
			raw, _ := readTranscript(path)
			mailboxRaw, _ := os.ReadFile(path + ".mailbox")
			t.Fatalf("heartbeat wake was not delivered after restart; queue=%+v state=%+v transcript=%s mailbox=%s", queue, state, raw, mailboxRaw)
		}
		f.command(map[string]any{"type": "heartbeat_manage", "activeSessionId": active, "jobId": jobID, "action": "pause"})
		worker, err = supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(int(worker.DescriptorSnapshot().PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restart(t)
		reopen(path)
		mailbox, err = openMailbox(path)
		if err != nil {
			t.Fatal(err)
		}
		defer mailbox.Close()
		if !mailbox.Withdrawn(inputID) || len(mailbox.Pending()) != 0 {
			t.Fatalf("heartbeat withdrawal was not recovered: %+v", mailbox.Pending())
		}
	})
	f.t = t
	run("mailbox-inputs", "low agent message retry after piggyback", func(t *testing.T) {
		f.t = t
		sender := create("low-agent-sender", nil)
		receiver := create("low-agent-receiver", nil)
		active := id(receiver)
		path := receiver["sessionFile"].(string)
		senderPath := sender["sessionFile"].(string)
		send := func(senderID, receiverID string) {
			f.command(map[string]any{"type": "send_message", "fromActiveSessionId": senderID, "targetActiveSessionId": receiverID, "messageId": "LOW_AGENT_ID", "message": "LOW_AGENT_MARKER", "priority": "low"})
		}
		send(id(sender), active)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "LOW_AGENT_READY"})
		body := nextRequestWith(t, requests, "LOW_AGENT_MARKER")
		if body == "" {
			t.Fatal("low agent message not delivered with next turn")
		}
		if !strings.Contains(body, "LOW_AGENT_READY") {
			t.Fatal("held low notice replaced the user's prompt")
		}
		f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(sender), "targetActiveSessionId": active, "message": "LOW_AGENT_NEXT"})
		if nextRequestWith(t, requests, "LOW_AGENT_NEXT") == "" {
			t.Fatal("next agent message did not arrive")
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(int(worker.DescriptorSnapshot().PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restart(t)
		receiver, sender = reopen(path), reopen(senderPath)
		active = id(receiver)
		send(id(sender), active)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "LOW_AGENT_BARRIER"})
		raw, err := readTranscript(path)
		if err != nil {
			t.Fatal(err)
		}
		count, prompts := 0, 0
		for _, line := range strings.Split(string(raw), "\n") {
			var row struct {
				Type    string          `json:"type"`
				Content json.RawMessage `json:"content"`
				Message json.RawMessage `json:"message"`
			}
			if json.Unmarshal([]byte(line), &row) != nil {
				continue
			}
			if row.Type == "custom_message" && strings.Contains(string(row.Content), "LOW_AGENT_MARKER") {
				count++
			}
			if row.Type == "message" && strings.Contains(string(row.Message), "LOW_AGENT_READY") {
				prompts++
			}
		}
		if count != 1 || prompts != 1 {
			t.Fatalf("low message delivered %d times, user prompt saved %d times", count, prompts)
		}
	})
	f.t = t
	run("mailbox-inputs", "cleared agent mailbox input does not replay", func(t *testing.T) {
		f.t = t
		sender := create("clear-agent-sender", nil)
		receiver := create("clear-agent-receiver", nil)
		active := id(receiver)
		path := receiver["sessionFile"].(string)
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "agent-clear"})
		f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(sender), "targetActiveSessionId": active, "messageId": "AGENT_CLEAR_ID", "message": "AGENT_CLEAR_MARKER"})
		f.command(map[string]any{"type": "agent_messages_clear", "activeSessionId": active})
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(int(worker.DescriptorSnapshot().PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restart(t)
		receiver = reopen(path)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(receiver), "message": "AGENT_CLEAR_BARRIER"})
		body := nextRequestWith(t, requests, "AGENT_CLEAR_BARRIER")
		if strings.Contains(body, "AGENT_CLEAR_MARKER") {
			t.Fatal("cleared agent message replayed after restart")
		}
	})
	f.t = t
	run("mailbox-inputs", "agent mailbox recovers without inbox journal", func(t *testing.T) {
		f.t = t
		sender := create("mailbox-agent-sender", nil)
		receiver := create("mailbox-agent-receiver", nil)
		active := id(receiver)
		path := receiver["sessionFile"].(string)
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "agent-mailbox-recovery"})
		f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(sender), "targetActiveSessionId": active, "messageId": "AGENT_RECOVER_ID", "message": "AGENT_RECOVER_MARKER"})
		queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
		if len(queue["steering"].([]any)) == 0 {
			t.Fatal("agent wake not queued")
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {
			if err := clearJournal(descriptor.RecoveryJournalPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			artifact := core.SessionArtifactDirForLog(path)
			if artifact == nil {
				t.Fatal("session artifact directory unavailable")
			}
			if err := os.Remove(filepath.Join(*artifact, core.InboxJournalFile)); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
		receiver = reopen(path)
		if nextRequestWith(t, requests, "AGENT_RECOVER_MARKER") == "" {
			t.Fatal("mailbox input did not reach the model after restart")
		}
	})
	f.t = t
	run("mailbox-inputs", "direct agent delivery survives worker kill", func(t *testing.T) {
		f.t = t
		settings := filepath.Join(dir, "settings.json")
		previous, readErr := os.ReadFile(settings)
		if readErr != nil && !os.IsNotExist(readErr) {
			t.Fatal(readErr)
		}
		if err := os.WriteFile(settings, []byte(`{"agentInbox":{"enabled":false}}`), 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if readErr == nil {
				_ = os.WriteFile(settings, previous, 0600)
			} else {
				_ = os.Remove(settings)
			}
		})
		sender, receiver := create("direct-sender", nil), create("direct-receiver", nil)
		active, path := id(receiver), receiver["sessionFile"].(string)
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "direct-agent-test"})
		f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(sender), "targetActiveSessionId": active, "messageId": "DIRECT_AGENT_ID", "message": "DIRECT_AGENT_MARKER"})
		queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})["data"].(map[string]any)
		if !strings.Contains(fmt.Sprint(queue["steering"]), "DIRECT_AGENT_MARKER") {
			t.Fatalf("direct agent queue: %+v", queue)
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		descriptor := worker.DescriptorSnapshot()
		if err := syscall.Kill(int(descriptor.PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restartAfterPrepared(t, stop, func(*Supervisor) {})
		reopen(path)
		body := nextRequestWith(t, requests, "DIRECT_AGENT_MARKER")
		if strings.Count(body, "DIRECT_AGENT_MARKER") != 1 {
			t.Fatalf("direct agent delivery: %s", body)
		}
	})
	run("mailbox-inputs", "agent message retry after worker kill", func(t *testing.T) {
		f.t = t
		sender := create("retry-agent-sender", nil)
		receiver := create("retry-agent-receiver", nil)
		receiverPath := receiver["sessionFile"].(string)
		senderPath := sender["sessionFile"].(string)
		active := id(receiver)
		send := func(senderID, receiverID string) {
			f.command(map[string]any{"type": "send_message", "fromActiveSessionId": senderID, "targetActiveSessionId": receiverID, "messageId": "AGENT_RETRY_ID", "message": "AGENT_RETRY_MARKER"})
		}
		send(id(sender), active)
		if nextRequestWith(t, requests, "AGENT_RETRY_MARKER") == "" {
			t.Fatal("agent message did not reach the model")
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "AGENT_RETRY_READY"})
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(int(worker.DescriptorSnapshot().PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restart(t)
		receiver = reopen(receiverPath)
		sender = reopen(senderPath)
		active = id(receiver)
		send(id(sender), active)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "AGENT_RETRY_BARRIER"})
		transcript, err := readTranscript(receiverPath)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, line := range strings.Split(string(transcript), "\n") {
			var row struct {
				Type    string          `json:"type"`
				Content json.RawMessage `json:"content"`
			}
			if json.Unmarshal([]byte(line), &row) == nil && row.Type == "custom_message" && strings.Contains(string(row.Content), "AGENT_RETRY_MARKER") {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("agent message delivered %d times", count)
		}
	})
	f.t = t
	run("mailbox-inputs", "agent message remains in transcript after worker kill", func(t *testing.T) {
		f.t = t
		sender := create("agent-restart-sender", nil)
		receiver := create("agent-restart-receiver", nil)
		active := id(receiver)
		path := receiver["sessionFile"].(string)
		f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(sender), "targetActiveSessionId": active, "message": "AGENT_RESTART_MARKER"})
		if nextRequestWith(t, requests, "AGENT_RESTART_MARKER") == "" {
			t.Fatal("agent message did not reach the model")
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "AGENT_RESTART_READY"})
		raw, err := readTranscript(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "AGENT_RESTART_MARKER") {
			t.Fatal("agent message reached model but was not persisted")
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(int(worker.DescriptorSnapshot().PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restart(t)
		receiver = reopen(path)
		active = id(receiver)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "AGENT_RESTART_BARRIER"})
		body := nextRequestWith(t, requests, "AGENT_RESTART_BARRIER")
		if !strings.Contains(body, "AGENT_RESTART_MARKER") {
			t.Fatalf("agent message missing from reopened model context: %s", body)
		}
	})
	f.t = t
	run("mailbox-recovery", "mailbox follows session replacement", func(t *testing.T) {
		f.t = t
		session := create("mailbox-switch", nil)
		active := id(session)
		oldPath := session["sessionFile"].(string)
		pause := f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "switch-test"})
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "MAILBOX_SWITCH_CLEARED"})
		queued := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})
		queueJSON, err := json.Marshal(queued["data"])
		if err != nil || !strings.Contains(string(queueJSON), "MAILBOX_SWITCH_CLEARED") {
			t.Fatalf("prompt was not queued before replacement: %s (%v)", queueJSON, err)
		}
		f.command(map[string]any{"type": "new_session", "activeSessionId": active})
		oldMailbox, err := openMailbox(oldPath)
		if err != nil {
			t.Fatal(err)
		}
		if pending := oldMailbox.Pending(); len(pending) != 0 {
			t.Fatalf("old session retained cleared input: %+v", pending)
		}
		if err := oldMailbox.Close(); err != nil {
			t.Fatal(err)
		}
		state := f.command(map[string]any{"type": "get_state", "activeSessionId": active})["data"].(map[string]any)
		newPath, ok := state["sessionFile"].(string)
		if !ok || newPath == "" || newPath == oldPath {
			t.Fatalf("new session path: %#v", state)
		}
		f.command(map[string]any{"type": "release_session_input_pause", "activeSessionId": active, "pauseId": pause["data"].(map[string]any)["pauseId"]})
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "MAILBOX_SWITCH_MARKER"})
		transcripts, err := core.TranscriptsForHome(dir)
		if err != nil {
			t.Fatal(err)
		}
		var count int
		if err := transcripts.Database().QueryRow(`SELECT count(*) FROM mailbox_events WHERE session_id = ? AND payload LIKE ?`, newPath, "%MAILBOX_SWITCH_MARKER%").Scan(&count); err != nil || count == 0 {
			t.Fatalf("new session mailbox missing input: count=%d err=%v", count, err)
		}
	})
	f.t = t
	run("mailbox-recovery", "mailbox recovers transcript without delivered marker", func(t *testing.T) {
		f.t = t
		session := create("mailbox-transcript", nil)
		active := id(session)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "MAILBOX_TRANSCRIPT_MARKER", "admissionId": "mailbox-transcript-id"})
		path := session["sessionFile"].(string)
		database, err := db.OpenHome(dir)
		if err != nil {
			t.Fatal(err)
		}
		var seq int64
		var payload string
		if err := database.QueryRow(`SELECT seq, payload FROM mailbox_events WHERE session_id = ? ORDER BY seq DESC LIMIT 1`, path).Scan(&seq, &payload); err != nil {
			t.Fatal(err)
		}
		var last struct {
			Action string `json:"action"`
		}
		if err := json.Unmarshal([]byte(payload), &last); err != nil || last.Action != "consumed" {
			t.Fatalf("last record is not delivery: %s (%v)", payload, err)
		}
		if _, err := database.Exec(`DELETE FROM mailbox_events WHERE session_id = ? AND seq = ?`, path, seq); err != nil {
			t.Fatal(err)
		}
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(int(worker.DescriptorSnapshot().PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restart(t)
		session = reopen(path)
		active = id(session)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "MAILBOX_TRANSCRIPT_MARKER", "admissionId": "mailbox-transcript-id"})
		rows := f.command(map[string]any{"type": "get_messages", "activeSessionId": active})
		raw, err := json.Marshal(rows["data"])
		if err != nil {
			t.Fatal(err)
		}
		if count := strings.Count(string(raw), "MAILBOX_TRANSCRIPT_MARKER"); count != 1 {
			t.Fatalf("input appeared %d times in transcript: %s", count, raw)
		}
	})
	f.t = t
	run("mailbox-recovery", "mailbox retry after worker kill", func(t *testing.T) {
		f.t = t
		session := create("mailbox-retry", nil)
		active := id(session)
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": active, "leaseKey": "mailbox-test"})
		f.command(map[string]any{"type": "prompt", "activeSessionId": active, "message": "MAILBOX_RETRY_MARKER", "admissionId": "mailbox-retry-id"})
		queue := f.command(map[string]any{"type": "get_queue", "activeSessionId": active})
		queueJSON, err := json.Marshal(queue["data"])
		if err != nil || !strings.Contains(string(queueJSON), "MAILBOX_RETRY_MARKER") {
			t.Fatalf("prompt was not queued before worker kill: %s (%v)", queueJSON, err)
		}
		path := session["sessionFile"].(string)
		worker, err := supervisor.registry.Resolve(active)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(int(worker.DescriptorSnapshot().PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restart(t)
		session = reopen(path)
		active = id(session)
		if nextRequestWith(t, requests, "MAILBOX_RETRY_MARKER") == "" {
			t.Fatal("accepted input did not reach the model after restart")
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "MAILBOX_RETRY_MARKER", "admissionId": "mailbox-retry-id"})
		rows := f.command(map[string]any{"type": "get_messages", "activeSessionId": active})
		raw, err := json.Marshal(rows["data"])
		if err != nil {
			t.Fatal(err)
		}
		if count := strings.Count(string(raw), "MAILBOX_RETRY_MARKER"); count != 1 {
			t.Fatalf("input appeared %d times in transcript: %s", count, raw)
		}
	})
	f.t = t
	run("messaging", "delete running child retires worker", func(t *testing.T) {
		f.t = t
		defer close(releaseDeleteChild)
		_ = f.conn.SetDeadline(time.Now().Add(90 * time.Second))
		deleteParent := create("delete-parent", nil)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(deleteParent), "message": "DELETE_SPAWN_FIXTURE"})
		select {
		case <-deleteChildStarted:
		case <-time.After(20 * time.Second):
			t.Fatal("child did not start")
		}
		roster := f.command(map[string]any{"type": "get_rlm_children", "activeSessionId": id(deleteParent)})["data"]
		encoded, _ := json.Marshal(roster)
		if !strings.Contains(string(encoded), "delete-child") {
			t.Fatalf("running child absent from roster: %s", encoded)
		}
		children := roster.(map[string]any)["children"].([]any)
		child := children[0].(map[string]any)
		childID := child["rlm_child_id"].(string)
		childActiveID := child["active_session_id"].(string)
		result := f.command(map[string]any{"type": "delete_rlm_subagent", "activeSessionId": id(deleteParent), "childId": childID})
		if result["data"].(map[string]any)["deleted"] != true {
			t.Fatalf("delete result = %#v", result)
		}
		roster = f.command(map[string]any{"type": "get_rlm_children", "activeSessionId": id(deleteParent)})["data"]
		encoded, _ = json.Marshal(roster)
		if strings.Contains(string(encoded), "delete-child") {
			t.Fatalf("deleted child remains in roster: %s", encoded)
		}
		sessions := f.command(map[string]any{"type": "list"})["data"].(map[string]any)["sessions"].([]any)
		for _, item := range sessions {
			row := item.(map[string]any)
			if row["activeSessionId"] == childActiveID {
				t.Fatalf("deleted child remains in daemon list: %#v", row)
			}
		}
	})
	f.t = t
	run("messaging", "delete running child closes grandchildren", func(t *testing.T) {
		f.t = t
		defer close(releaseNested)
		_ = f.conn.SetDeadline(time.Now().Add(90 * time.Second))
		parent := create("nested-parent", nil)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(parent), "message": "NESTED_PARENT_SPAWN"})
		select {
		case <-nestedGrandchildStarted:
		case <-time.After(20 * time.Second):
			t.Fatal("grandchild did not start")
		}
		roster := f.command(map[string]any{"type": "get_rlm_children", "activeSessionId": id(parent)})["data"].(map[string]any)["children"].([]any)
		child := roster[0].(map[string]any)
		childID := child["rlm_child_id"].(string)
		childActiveID := child["active_session_id"].(string)
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": childActiveID})
		grandchildren := f.command(map[string]any{"type": "get_rlm_children", "activeSessionId": childActiveID})["data"].(map[string]any)["children"].([]any)
		grandActiveID := grandchildren[0].(map[string]any)["active_session_id"].(string)
		f.command(map[string]any{"type": "prompt", "activeSessionId": childActiveID, "message": "NESTED_CHILD_BLOCK"})
		select {
		case <-nestedChildStarted:
		case <-time.After(20 * time.Second):
			t.Fatal("child did not block")
		}
		result := f.command(map[string]any{"type": "delete_rlm_subagent", "activeSessionId": id(parent), "childId": childID})
		if result["data"].(map[string]any)["deleted"] != true {
			t.Fatalf("delete result: %#v", result)
		}
		sessions := f.command(map[string]any{"type": "list"})["data"].(map[string]any)["sessions"].([]any)
		for _, item := range sessions {
			row := item.(map[string]any)
			if row["activeSessionId"] == childActiveID || row["activeSessionId"] == grandActiveID {
				t.Fatalf("deleted family remains: %#v", row)
			}
		}
	})
	f.t = t
	run("messaging", "passive sibling after restart", func(t *testing.T) {
		f.t = t
		owner := create("sibling-owner", nil)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(owner), "message": "PASSIVE_SIBLING_SETUP"})
		rows := f.command(map[string]any{"type": "list"})
		raw, _ := json.Marshal(rows)
		var firstPath string
		childrenByName := map[string]string{}
		var findFirst func(any)
		findFirst = func(v any) {
			switch value := v.(type) {
			case map[string]any:
				if name, ok := value["sessionName"].(string); ok {
					if active, ok := value["activeSessionId"].(string); ok {
						childrenByName[name] = active
					}
					if name == "sib-first" {
						firstPath, _ = value["sessionFile"].(string)
					}
				}
				for _, nested := range value {
					findFirst(nested)
				}
			case []any:
				for _, nested := range value {
					findFirst(nested)
				}
			}
		}
		findFirst(rows)
		if firstPath == "" || childrenByName["sib-first"] == "" || childrenByName["sib-second"] == "" {
			t.Fatalf("child identity missing: %s", raw)
		}
		for _, name := range []string{"sib-first", "sib-second"} {
			f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": childrenByName[name]})
		}
		oldSiblingID := childrenByName["sib-second"]
		restart(t)
		first := reopen(firstPath)
		waitForRecipient := func(marker string) {
			t.Helper()
			deadline := time.NewTimer(15 * time.Second)
			defer deadline.Stop()
			var lastSender string
			for {
				select {
				case request := <-requests:
					var body struct {
						Messages []struct {
							Role    string          `json:"role"`
							Content json.RawMessage `json:"content"`
						} `json:"messages"`
					}
					if json.Unmarshal([]byte(request), &body) == nil {
						for _, message := range body.Messages {
							if message.Role == "user" && strings.Contains(string(message.Content), marker) {
								return
							}
						}
					}
					if strings.Contains(request, "SIBLING_SEND_FIXTURE") {
						lastSender = request
					}
				case <-deadline.C:
					if len(lastSender) > 8000 {
						lastSender = lastSender[len(lastSender)-8000:]
					}
					t.Fatalf("recipient did not receive %s; sender request tail: %s", marker, lastSender)
				}
			}
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(first), "message": "SIBLING_SESSION_PROMPT_FIXTURE"})
		waitForRecipient("SESSION_NAME_DELIVERED")
		delete(childrenByName, "sib-second")
		findFirst(f.command(map[string]any{"type": "list"}))
		if childrenByName["sib-second"] == "" {
			t.Fatal("prompted sibling missing from live roster")
		}
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": childrenByName["sib-second"]})
		restart(t)
		first = reopen(firstPath)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(first), "message": "SIBLING_SEND_FIXTURE"})
		waitForRecipient("PASSIVE_SIBLING_DELIVERED")
		delete(childrenByName, "sib-second")
		findFirst(f.command(map[string]any{"type": "list"}))
		if childrenByName["sib-second"] == "" {
			t.Fatal("messaged sibling missing from live roster")
		}
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": childrenByName["sib-second"]})
		restart(t)
		first = reopen(firstPath)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(first), "message": "SIBLING_SEND_ALIAS_FIXTURE:" + oldSiblingID})
		waitForRecipient("OLD_ID_DELIVERED")
	})
	f.t = t
	run("messaging", "restart and messaging", func(t *testing.T) {
		f.t = t
		paths := []string{parent["sessionFile"].(string), children[0]["sessionFile"].(string), children[1]["sessionFile"].(string)}
		passiveContext := create("passive-context", parent)
		passiveResume := create("passive-resume", parent)
		passiveSetContext := create("passive-set-context", parent)
		passiveMessage := create("passive-message", parent)
		restart(t)
		parent = reopen(paths[0])
		roster := f.command(map[string]any{"type": "get_rlm_children", "activeSessionId": id(parent)})
		rosterJSON, _ := json.Marshal(roster["data"])
		for _, name := range []string{"child-a", "child-b"} {
			if !strings.Contains(string(rosterJSON), name) {
				t.Errorf("reseeded roster missing %s", name)
			}
		}
		f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(parent), "targetActiveSessionId": id(passiveMessage), "message": "STALE_ID_MESSAGE"})
		if nextRequestWith(t, requests, "STALE_ID_MESSAGE") == "" {
			t.Fatal("stale target did not receive message")
		}
		state := f.command(map[string]any{"type": "get_state", "activeSessionId": id(passiveMessage)})["data"].(map[string]any)
		if state["runtimeKind"] != "subagent" {
			t.Fatalf("revived child lost runtime identity: %#v", state)
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(passiveMessage), "message": "STALE_ID_PROMPT"})
		if nextRequestWith(t, requests, "STALE_ID_PROMPT") == "" {
			t.Fatal("stale target did not receive prompt")
		}
		restart(t)
		parent = reopen(paths[0])
		for i, stale := range []string{id(passiveMessage), id(state)} {
			marker := fmt.Sprintf("OLDER_STALE_ID_%d", i)
			f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(parent), "targetActiveSessionId": stale, "message": marker})
			if nextRequestWith(t, requests, marker) == "" {
				t.Fatalf("%s was not delivered", marker)
			}
		}
		f.command(map[string]any{"type": "get_session_context", "activeSessionId": passiveContext["sessionId"]})
		f.command(map[string]any{"type": "set_session_context", "activeSessionId": passiveSetContext["sessionId"], "messages": []any{}})
		resumeID := "resume-passive-child"
		if err := f.enc.Encode(map[string]any{"type": "command", "id": resumeID, "protocol": map[string]any{"name": "beehive.daemon", "version": 7}, "command": map[string]any{"type": "resume_queue", "activeSessionId": passiveResume["sessionId"]}}); err != nil {
			t.Fatal(err)
		}
		for {
			var reply map[string]any
			if err := f.dec.Decode(&reply); err != nil {
				t.Fatal(err)
			}
			if reply["id"] == resumeID {
				if reply["success"] != false || reply["error"] != "No queued work to resume" {
					t.Fatalf("resume passive child: %#v", reply)
				}
				break
			}
		}
		children = []map[string]any{reopen(paths[1]), reopen(paths[2])}
		for i, child := range children {
			for _, pair := range [][2]map[string]any{{child, parent}, {parent, child}} {
				marker := fmt.Sprintf("restart-%d-%s", i, id(pair[0]))
				f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(pair[0]), "targetActiveSessionId": id(pair[1]), "message": marker, "priority": "default"})
				body := nextRequestWith(t, requests, marker)
				if body == "" {
					t.Fatalf("no restarted message request for %s", marker)
				}
				if count := strings.Count(body, marker); count != 1 {
					t.Errorf("restarted message %s appears %d times", marker, count)
				}
			}
		}
	})
	f.t = t
	run("messaging", "message after abort", func(t *testing.T) {
		f.t = t
		f.command(map[string]any{"type": "prompt", "activeSessionId": id(parent), "message": "BLOCK_PARENT_TURN"})
		nextRequestWith(t, requests, "BLOCK_PARENT_TURN")
		f.command(map[string]any{"type": "abort", "activeSessionId": id(parent)})
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": id(parent)})
		f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(children[0]), "targetActiveSessionId": id(parent), "message": "MESSAGE_AFTER_ABORT", "priority": "high"})
		body := nextRequestWith(t, requests, "MESSAGE_AFTER_ABORT")
		if strings.Count(body, "MESSAGE_AFTER_ABORT") != 1 {
			t.Fatal("message after abort did not reach the next request exactly once")
		}
	})
	f.t = t
	run("messaging", "sibling acknowledgment does not wake parent", func(t *testing.T) {
		f.t = t
		owner := create("coordinator", nil)
		sender := create("sender", owner)
		receiver := create("receiver", owner)
		send := func(from map[string]any, marker string) {
			t.Helper()
			f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(from), "targetActiveSessionId": id(receiver), "message": marker, "priority": "high"})
			if nextRequestWith(t, requests, marker) == "" {
				t.Fatal("child missed", marker)
			}
			f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": id(receiver)})
		}
		for _, marker := range []string{"SIBLING_STARTED", "SIBLING_PROGRESS"} {
			send(sender, marker)
			store, err := OpenSessionFile(receiver["sessionFile"].(string))
			if err != nil {
				t.Fatal(err)
			}
			if _, _, pending := pendingChildTurnNotice(store.Branch(), true); pending {
				t.Fatal("sibling acknowledgment would notify parent on restart")
			}
			for _, row := range store.Entries {
				if string(row.Fields["customType"]) == `"rlm_turn_end_notice"` {
					t.Fatal("sibling acknowledgment notified parent")
				}
			}
		}
		send(owner, "PARENT_QUESTION")
		if nextRequestWith(t, requests, "Automatic child turn-end notice") == "" {
			t.Fatal("parent did not receive fallback answer to its own question")
		}
	})
	f.t = t
	run("messaging", "child plain-text completion", func(t *testing.T) {
		f.t = t
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(parent), "message": "SPAWN_FIXTURE_CHILD", "streamingBehavior": "followUp"})
		timer := time.NewTimer(15 * time.Second)
		defer timer.Stop()
		sawChild := false
		for {
			select {
			case body := <-requests:
				if strings.Contains(body, "CHILD_PROMPT_FIXTURE") && !strings.Contains(body, "SPAWN_FIXTURE_CHILD") {
					sawChild = true
				}
				if strings.Contains(body, "SPAWN_FIXTURE_CHILD") && strings.Contains(body, "CHILD_FINISHED_TEXT") {
					if !sawChild {
						t.Fatal("child model did not receive its prompt")
					}
					return
				}
			case <-timer.C:
				t.Fatalf("parent did not receive child's plain-text completion; child request observed=%v; children=%v", sawChild, f.command(map[string]any{"type": "get_rlm_children", "activeSessionId": id(parent)}))
			}
		}
	})
	f.t = t
	run("goals-restart", "fork cwd and export keep session history", func(t *testing.T) {
		f.t = t
		session := create("fork-export", nil)
		active := id(session)
		originalPath := session["sessionFile"].(string)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": active, "message": "NAVIGATION_FORK_MARKER"})
		header := f.command(map[string]any{"type": "get_session_header", "activeSessionId": active})["data"].(map[string]any)["header"].(map[string]any)
		if header["id"] != session["sessionId"] {
			t.Fatalf("session header: %+v", header)
		}
		stats := f.command(map[string]any{"type": "get_session_stats", "activeSessionId": active})["data"].(map[string]any)
		if stats["totalMessages"].(float64) < 2 {
			t.Fatalf("session stats: %+v", stats)
		}
		text := f.command(map[string]any{"type": "get_last_assistant_text", "activeSessionId": active})["data"].(map[string]any)["text"]
		if value, ok := text.(string); !ok || value == "" {
			t.Fatalf("last assistant text: %v", text)
		}
		page := f.command(map[string]any{"type": "get_messages", "activeSessionId": active, "page": map[string]any{"from": "start", "limit": 20}})["data"].(map[string]any)
		if !strings.Contains(fmt.Sprint(page["messages"]), "NAVIGATION_FORK_MARKER") {
			t.Fatalf("transcript page: %+v", page)
		}
		history := f.command(map[string]any{"type": "get_session_messages", "activeSessionId": active, "start": 0, "limit": 20, "roles": []string{"user"}})["data"].(map[string]any)
		if !strings.Contains(fmt.Sprint(history["messages"]), "NAVIGATION_FORK_MARKER") {
			t.Fatalf("role-filtered history: %+v", history)
		}
		response := f.command(map[string]any{"type": "get_user_messages_for_forking", "activeSessionId": active})
		messages := response["data"].(map[string]any)["messages"].([]any)
		var entryID string
		for _, value := range messages {
			if row, ok := value.(map[string]any); ok && row["text"] == "NAVIGATION_FORK_MARKER" {
				entryID, _ = row["entryId"].(string)
			}
		}
		if entryID == "" {
			t.Fatalf("fork entry not found: %+v", messages)
		}
		f.command(map[string]any{"type": "fork", "activeSessionId": active, "entryId": entryID, "position": "at"})
		state := f.command(map[string]any{"type": "get_state", "activeSessionId": active})["data"].(map[string]any)
		if state["sessionFile"] == originalPath {
			t.Fatal("fork did not switch to a new session")
		}
		cwd := t.TempDir()
		f.command(map[string]any{"type": "set_session_cwd", "activeSessionId": active, "cwd": cwd})
		state = f.command(map[string]any{"type": "get_state", "activeSessionId": active})["data"].(map[string]any)
		if state["cwd"] != cwd {
			t.Fatalf("cwd after replacement: %v", state["cwd"])
		}
		output := filepath.Join(cwd, "export.jsonl")
		f.command(map[string]any{"type": "export_jsonl", "activeSessionId": active, "outputPath": output})
		body, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), "NAVIGATION_FORK_MARKER") {
			t.Fatalf("fork export lost selected history: %s", body)
		}
		f.command(map[string]any{"type": "get_context_tree", "activeSessionId": active})
	})
	run("goals-restart", "model settings persist through worker commands", func(t *testing.T) {
		f.t = t
		session := create("settings-actor", nil)
		active, path := id(session), session["sessionFile"].(string)
		scoped := []any{map[string]any{"model": map[string]any{"provider": "openai", "id": "text"}}}
		f.command(map[string]any{"type": "set_scoped_models", "activeSessionId": active, "scopedModels": scoped})
		f.command(map[string]any{"type": "set_service_tier", "activeSessionId": active, "serviceTier": "default"})
		state := f.command(map[string]any{"type": "get_connection_state", "activeSessionId": active})["data"].(map[string]any)
		if state["serviceTier"] != "default" || len(state["scopedModels"].([]any)) != 1 {
			t.Fatalf("settings state: %+v", state)
		}
		store, err := OpenSessionFile(path)
		if err != nil {
			t.Fatal(err)
		}
		scopedRow, tierRow := false, false
		for _, entry := range store.Entries {
			if entry.Type == "custom" && rawStringValue(entry.Fields["customType"]) == "scoped_models_setting" {
				scopedRow = true
			}
			if entry.Type == "service_tier_change" {
				tierRow = true
			}
		}
		if !scopedRow || !tierRow {
			t.Fatalf("settings rows missing: scoped=%v tier=%v", scopedRow, tierRow)
		}
	})
	run("goals-restart", "replacement aborts user bash", func(t *testing.T) {
		f.t = t
		session := create("bash-replacement", nil)
		active, oldPath := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "execute_bash", "activeSessionId": active, "command": "printf BASH_OLD_SESSION_MARKER; exec sleep 60"})
		deadline := time.NewTimer(10 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case <-deadline.C:
				t.Fatal("user bash did not start")
			default:
			}
			state := f.command(map[string]any{"type": "get_connection_state", "activeSessionId": active})["data"].(map[string]any)
			if state["isBashRunning"] == true {
				break
			}
		}
		f.command(map[string]any{"type": "new_session", "activeSessionId": active})
		state := f.command(map[string]any{"type": "get_connection_state", "activeSessionId": active})["data"].(map[string]any)
		if state["isBashRunning"] == true {
			t.Fatal("old user bash survived session replacement")
		}
		newPath, ok := state["sessionFile"].(string)
		if !ok || newPath == oldPath {
			t.Fatalf("replacement session path: %v", state["sessionFile"])
		}
		data, err := readTranscript(newPath)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("BASH_OLD_SESSION_MARKER")) {
			t.Fatal("old bash output appeared in replacement transcript")
		}
		oldStore, err := OpenSessionFile(oldPath)
		if err != nil {
			t.Fatal(err)
		}
		saved := false
		for _, entry := range oldStore.Entries {
			var message struct {
				Role      string `json:"role"`
				Cancelled bool   `json:"cancelled"`
			}
			if entry.Type == "message" && json.Unmarshal(entry.Fields["message"], &message) == nil && message.Role == "bashExecution" && message.Cancelled {
				saved = true
			}
		}
		if !saved {
			t.Fatal("cancelled bash result was not saved in the old session")
		}
	})
	run("goals-restart", "ACP server settings through worker commands", func(t *testing.T) {
		f.t = t
		session := create("acp-settings", nil)
		active := id(session)
		f.command(map[string]any{"type": "replace_acp_mcp_servers", "activeSessionId": active, "ownerId": "owner", "servers": []any{map[string]any{"type": "stdio", "name": "fixture", "command": "cat"}}})
		f.command(map[string]any{"type": "replace_acp_mcp_servers", "activeSessionId": active, "ownerId": "owner", "servers": []any{}})
	})
	run("goals-restart", "input settings through worker commands", func(t *testing.T) {
		f.t = t
		session := create("input-settings", nil)
		active := id(session)
		t.Cleanup(func() {
			f.command(map[string]any{"type": "set_steering_mode", "activeSessionId": active, "mode": "all"})
		})
		f.command(map[string]any{"type": "set_steering_mode", "activeSessionId": active, "mode": "one-at-a-time"})
		f.command(map[string]any{"type": "set_auto_compaction", "activeSessionId": active, "enabled": false})
		f.command(map[string]any{"type": "mark_anthropic_warning_shown", "activeSessionId": active})
		f.command(map[string]any{"type": "abort_retry", "activeSessionId": active})
		state := f.command(map[string]any{"type": "get_connection_state", "activeSessionId": active})["data"].(map[string]any)
		if state["steeringMode"] != "one-at-a-time" || state["autoCompactionEnabled"] != false {
			t.Fatalf("input settings: %+v", state)
		}
		summary := f.command(map[string]any{"type": "get_state", "activeSessionId": active})["data"].(map[string]any)
		if summary["anthropicWarningShown"] != true {
			t.Fatalf("warning setting: %+v", summary)
		}
	})
	run("goals-restart", "session rename persists through worker commands", func(t *testing.T) {
		f.t = t
		session := create("rename-original", nil)
		active, path := id(session), session["sessionFile"].(string)
		f.command(map[string]any{"type": "rename", "activeSessionId": active, "name": "renamed-first"})
		f.command(map[string]any{"type": "set_session_name", "activeSessionId": active, "name": "renamed-second", "renamedBy": "parent"})
		summary := f.command(map[string]any{"type": "get_state", "activeSessionId": active})["data"].(map[string]any)
		if summary["sessionName"] != "renamed-second" {
			t.Fatalf("renamed session summary: %+v", summary)
		}
		store, err := OpenSessionFile(path)
		if err != nil {
			t.Fatal(err)
		}
		names, notice := 0, false
		for _, entry := range store.Entries {
			if entry.Type == "session_info" {
				names++
			}
			if entry.Type == "custom_message" && rawStringValue(entry.Fields["customType"]) == sessionRenamedCustomType && strings.Contains(rawStringValue(entry.Fields["content"]), "renamed-second` by parent") {
				notice = true
			}
		}
		if names < 2 || !notice {
			t.Fatalf("rename persistence: names=%d notice=%v", names, notice)
		}
	})
	run("goals-restart", "goal waits for child", func(t *testing.T) {
		f.t = t
		defer releaseGoal.Do(func() { close(releaseGoalChild) })
		fifo := filepath.Join(dir, "GOAL_CHILD_FIFO")
		if err := syscall.Mkfifo(fifo, 0600); err != nil {
			t.Fatal(err)
		}
		goalFIFO.Store(fifo)
		goalParent := create("goal-parent", nil)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(goalParent), "message": "GOAL_SPAWN_FIXTURE"})
		select {
		case <-goalChildStarted:
		case <-time.After(10 * time.Second):
			t.Fatal("goal child did not start")
		}
		for len(requests) > 0 {
			<-requests
		}
		blockedWindow := time.NewTimer(time.Second)
	waitForChild:
		for {
			select {
			case body := <-requests:
				if strings.Contains(body, "GOAL_SPAWN_FIXTURE") {
					t.Error("goal parent prompted while child works")
				}
			case <-blockedWindow.C:
				break waitForChild
			}
		}
		releaseGoal.Do(func() { close(releaseGoalChild) })
		// The child ends its model turn but still owns a shell. Force a
		// parent turn in that gap, like a user asking for a status update.
		roster := f.command(map[string]any{"type": "get_rlm_children", "activeSessionId": id(goalParent)})["data"].(map[string]any)
		childID := roster["children"].([]any)[0].(map[string]any)["active_session_id"]
		f.command(map[string]any{"type": "wait_for_idle", "activeSessionId": childID})
		// REPL admission can beat the shell opening its end of the pipe.
		deadline := time.Now().Add(5 * time.Second)
		writer, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		for errors.Is(err, syscall.ENXIO) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			writer, err = os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Close()
		state := f.command(map[string]any{"type": "get_state", "activeSessionId": childID})["data"].(map[string]any)
		if state["isStreaming"] != false || state["hasBackgroundBash"] != true {
			t.Fatalf("waiting child: streaming=%v, background=%v", state["isStreaming"], state["hasBackgroundBash"])
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(goalParent), "message": "PARENT_STATUS_CHECK"})
		if nextRequestWith(t, requests, "PARENT_STATUS_CHECK") == "" {
			t.Fatal("parent did not receive status request")
		}
		// Wait past the 10s text-only backoff, not just the first watchdog tick.
		select {
		case <-requests:
			t.Fatal("unexpected model request while child shell was running")
		case <-time.After(12 * time.Second):
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		// The child notice can trigger a text-only parent turn, which arms the goal's
		// 10-second no-progress backoff. A busy-child recheck can also take 20 seconds.
		timer := time.NewTimer(40 * time.Second)
		defer timer.Stop()
		for {
			select {
			case body := <-requests:
				if strings.Contains(body, "Continue the full goal across turns.") && strings.Contains(body, "GOAL_OBJECTIVE_FIXTURE") {
					return
				}
			case <-timer.C:
				t.Fatal("goal parent did not receive continuation after child completed")
			}
		}
	})
	f.t = t
	run("goals-restart", "slash goal on idle and busy sessions", func(t *testing.T) {
		f.t = t
		_ = f.conn.SetDeadline(time.Now().Add(90 * time.Second))
		expect := func(marker, what string) {
			t.Helper()
			timer := time.NewTimer(20 * time.Second)
			defer timer.Stop()
			for {
				select {
				case body := <-requests:
					if strings.Contains(body, marker) && strings.Contains(body, "Continue the full goal across turns.") {
						return
					}
				case <-timer.C:
					t.Fatalf("%s: no goal turn for %s", what, marker)
				}
			}
		}
		idle := create("slash-idle", nil)
		for len(requests) > 0 {
			<-requests
		}
		f.command(map[string]any{"type": "prompt", "activeSessionId": id(idle), "message": "/goal SLASH_IDLE_OBJECTIVE", "streamingBehavior": "steer", "queueIfBusy": true})
		expect("SLASH_IDLE_OBJECTIVE", "idle session")
		busy := create("slash-busy", nil)
		f.command(map[string]any{"type": "prompt", "activeSessionId": id(busy), "message": "SLASH_GOAL_BUSY", "queueIfBusy": true})
		time.Sleep(time.Second)
		f.command(map[string]any{"type": "prompt", "activeSessionId": id(busy), "message": "/goal SLASH_BUSY_OBJECTIVE", "streamingBehavior": "steer", "queueIfBusy": true})
		expect("SLASH_BUSY_OBJECTIVE", "busy session")
	})
	f.t = t
	run("goals-restart", "python goal API", func(t *testing.T) {
		f.t = t
		_ = f.conn.SetDeadline(time.Now().Add(90 * time.Second))
		target := create("python-goal-target", nil)
		f.command(map[string]any{"type": "prompt", "activeSessionId": id(target), "message": "/goal PYTHON_TARGET_OBJECTIVE", "queueIfBusy": true})
		if nextRequestWith(t, requests, "PYTHON_TARGET_OBJECTIVE") == "" {
			t.Fatal("target goal did not start")
		}
		goalAPITarget.Store(id(target))
		controller := create("python-goal-controller", nil)
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(controller), "message": "PYTHON_GOAL_API_FIXTURE"})
		if body := nextRequestWith(t, requests, "PYGOALSUCCESS"); body == "" {
			t.Fatal("python goal API sequence did not complete successfully")
		}
	})
	f.t = t
	run("goals-restart", "goal resumes after restart", func(t *testing.T) {
		f.t = t
		// Do not reuse an earlier goal: its no-progress backoff may already be minutes long.
		goalParent := create("restart-goal-parent", nil)
		f.command(map[string]any{"type": "prompt", "activeSessionId": id(goalParent), "message": "/goal RESTART_GOAL_OBJECTIVE", "queueIfBusy": true})
		if nextRequestWith(t, requests, "RESTART_GOAL_OBJECTIVE") == "" {
			t.Fatal("goal did not start")
		}
		for len(requests) > 0 {
			<-requests
		}
		restart(t)
		timer := time.NewTimer(40 * time.Second)
		defer timer.Stop()
		for {
			select {
			case body := <-requests:
				if strings.Contains(body, "RESTART_GOAL_OBJECTIVE") {
					return
				}
			case <-timer.C:
				t.Fatal("idle goal session was not revived and resumed after restart")
			}
		}
	})
	f.t = t
	run("messaging", "child marker crash after parent receipt", func(t *testing.T) {
		f.t = t
		parent := create("marker-parent", nil)
		child := create("marker-child", parent)
		parentID, parentPath := id(parent), parent["sessionFile"].(string)
		childID, childPath := id(child), child["sessionFile"].(string)
		f.command(map[string]any{"type": "acquire_session_input_pause", "activeSessionId": parentID, "leaseKey": "marker-test"})
		realSocket := filepath.Join(dir, "marker-real.sock")
		if err := os.Rename(socket, realSocket); err != nil {
			t.Fatal(err)
		}
		proxy, err := net.Listen("unix", socket)
		if err != nil {
			_ = os.Rename(realSocket, socket)
			t.Fatal(err)
		}
		blocked := make(chan string, 1)
		release := make(chan struct{})
		var restoreOnce sync.Once
		restore := func() {
			restoreOnce.Do(func() { _ = proxy.Close(); _ = os.Remove(socket); _ = os.Rename(realSocket, socket); close(release) })
		}
		defer restore()
		go func() {
			for {
				client, err := proxy.Accept()
				if err != nil {
					return
				}
				go func(client net.Conn) {
					defer client.Close()
					server, err := net.Dial("unix", realSocket)
					if err != nil {
						return
					}
					defer server.Close()
					var mu sync.Mutex
					blockedIDs := make(map[string]string)
					go func() {
						reader := bufio.NewReader(client)
						for {
							line, err := reader.ReadBytes('\n')
							if err != nil {
								_ = server.Close()
								return
							}
							var frame struct {
								ID      string `json:"id"`
								Command struct {
									Type      string `json:"type"`
									From      string `json:"fromActiveSessionId"`
									MessageID string `json:"messageId"`
								} `json:"command"`
							}
							if json.Unmarshal(line, &frame) == nil && frame.Command.Type == "send_message" && frame.Command.From == childID && strings.HasPrefix(frame.Command.MessageID, "child-turn:") {
								mu.Lock()
								blockedIDs[frame.ID] = frame.Command.MessageID
								mu.Unlock()
							}
							if _, err := server.Write(line); err != nil {
								return
							}
						}
					}()
					reader := bufio.NewReader(server)
					for {
						line, err := reader.ReadBytes('\n')
						if err != nil {
							return
						}
						var frame struct {
							ID      string `json:"id"`
							Success bool   `json:"success"`
						}
						if json.Unmarshal(line, &frame) == nil && frame.Success {
							mu.Lock()
							noticeID := blockedIDs[frame.ID]
							mu.Unlock()
							if noticeID != "" {
								select {
								case blocked <- noticeID:
								default:
								}
								<-release
							}
						}
						if _, err := client.Write(line); err != nil {
							return
						}
					}
				}(client)
			}
		}()
		f.command(map[string]any{"type": "prompt", "activeSessionId": childID, "message": "CHILD_MARKER_WINDOW"})
		var noticeID string
		select {
		case noticeID = <-blocked:
		case <-time.After(20 * time.Second):
			t.Fatal("parent receipt was not observed at proxy")
		}
		mailbox, err := openMailbox(parentPath)
		if err != nil {
			t.Fatal(err)
		}
		if !mailbox.Has(noticeID) || mailbox.Withdrawn(noticeID) {
			t.Fatalf("parent did not durably receive %s", noticeID)
		}
		if err := mailbox.Close(); err != nil {
			t.Fatal(err)
		}
		childStore, err := OpenSessionFile(childPath)
		if err != nil {
			t.Fatal(err)
		}
		turnID, _, pending := pendingChildTurnNotice(childStore.Branch(), false)
		if !pending {
			t.Fatal("sender marker was already persisted")
		}
		worker, err := supervisor.registry.Resolve(childID)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(int(worker.DescriptorSnapshot().PID), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		restore()
		restart(t)
		parent = reopen(parentPath)
		_ = reopen(childPath)
		deadline := time.NewTimer(20 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case <-deadline.C:
				t.Fatal("child did not persist its recovery marker")
			default:
			}
			childStore, err = OpenSessionFile(childPath)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, row := range childStore.Branch() {
				var typ string
				var marker struct {
					TurnID string `json:"turnId"`
				}
				_ = json.Unmarshal(row.Fields["customType"], &typ)
				_ = json.Unmarshal(row.Fields["data"], &marker)
				if row.Type == "custom" && typ == "rlm_turn_end_notice" && marker.TurnID == turnID {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		f.command(map[string]any{"type": "prompt_and_wait", "activeSessionId": id(parent), "message": "CHILD_MARKER_READ"})
		store, err := OpenSessionFile(parentPath)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, row := range store.Entries {
			if row.Type != "message" {
				continue
			}
			var message struct {
				Role       string          `json:"role"`
				ToolCallID string          `json:"toolCallId"`
				Content    json.RawMessage `json:"content"`
			}
			if json.Unmarshal(row.Fields["message"], &message) == nil && message.Role == "toolResult" && message.ToolCallID == "marker_read" {
				count += strings.Count(string(message.Content), "Automatic child turn-end notice")
			}
		}
		if count != 1 {
			t.Fatalf("parent read child notice %d times", count)
		}
	})
	f.t = t
	run("messaging", "message wakes a stopped child under its own id", func(t *testing.T) {
		f.t = t
		home := create("wake-parent", nil)
		child := create("wake-child", home)
		childID := id(child)
		restart(t)
		home = reopen(home["sessionFile"].(string))
		f.command(map[string]any{"type": "send_message", "fromActiveSessionId": id(home), "targetActiveSessionId": childID, "message": "WAKE_SAME_ID"})
		if nextRequestWith(t, requests, "WAKE_SAME_ID") == "" {
			t.Fatal("stopped child did not receive the message")
		}
		state := f.command(map[string]any{"type": "get_state", "activeSessionId": childID})["data"].(map[string]any)
		if got := id(state); got != childID {
			t.Fatalf("message woke the child under a new id %s, want %s", got, childID)
		}
	})
	f.t = t
	run("goals-restart", "boot failure is isolated and retryable", func(t *testing.T) {
		f.t = t
		original := create("boot-unaffected", nil)
		badOriginal := create("boot-affected", nil)
		originalID, originalPath := id(original), original["sessionFile"].(string)
		badPath := badOriginal["sessionFile"].(string)
		var descriptorPath string
		restartAfterPrepared(t, stop, func(next *Supervisor) {
			descriptorPath = filepath.Join(next.descriptorDir, "bad.json")
			d := WorkerDescriptor{Version: 2, WorkerID: "bad", PID: uint64(os.Getpid()), SocketPath: filepath.Join(dir, "bad.sock"), RecoveryJournalPath: filepath.Join(dir, "bad-journal"), SupervisorSocketPath: socket, RootActiveSessionID: "bad", Lifecycle: "ready", SessionFile: badPath}
			if err := PersistWorker(descriptorPath, d); err != nil {
				t.Fatal(err)
			}
		})
		f.command(map[string]any{"type": "list"})
		if got := id(reopen(originalPath)); got != originalID {
			t.Fatalf("unaffected id = %s, want %s", got, originalID)
		}
		requestID := "open-invalid-descriptor"
		if err := f.enc.Encode(map[string]any{"type": "command", "id": requestID, "protocol": map[string]any{"name": "beehive.daemon", "version": 7}, "command": map[string]any{"type": "create", "sessionPath": badPath, "config": map[string]any{"provider": "openai", "model": "text"}}}); err != nil {
			t.Fatal(err)
		}
		for {
			var response map[string]any
			if err := f.dec.Decode(&response); err != nil {
				t.Fatal(err)
			}
			if response["id"] == requestID {
				if response["success"] != false || !strings.Contains(fmt.Sprint(response["error"]), "descriptor") {
					t.Fatalf("failed session was not rejected: %#v", response)
				}
				break
			}
		}
		if err := workerdescriptors.Delete(descriptorPath); err != nil {
			t.Fatal(err)
		}
		if got := id(reopen(badPath)); got != id(badOriginal) {
			t.Fatalf("retry id = %s, want %s", got, id(badOriginal))
		}
	})
	run("goals-restart", "boot blocks session commands until adoption", func(t *testing.T) {
		f.t = t
		original := create("boot-adoption-gate", nil)
		var release func()
		restartAfterPrepared(t, graceful, func(next *Supervisor) {
			release = next.registry.AdoptionGuard(id(original))
		})
		release = sync.OnceFunc(release)
		defer release()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		connection := &clientConnection{id: "boot-test", pause: &ClientConnectionState{}}
		result := supervisor.DispatchClientCommand(ctx, connection, `{"type":"command","id":"boot","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"list"}}`)
		var response map[string]any
		if len(result.Frames) != 1 || json.Unmarshal(result.Frames[0], &response) != nil || response["success"] != false {
			t.Fatalf("session command ran before adoption: %s", result.Frames)
		}
		release()
		state := f.command(map[string]any{"type": "get_state", "activeSessionId": id(original)})["data"].(map[string]any)
		if id(state) != id(original) {
			t.Fatalf("adoption changed worker identity: %#v", state)
		}
	})
	run("goals-restart", "roster wake reuses dormant worker", func(t *testing.T) {
		f.t = t
		original := create("roster-dormant", nil)
		originalID := id(original)
		supervisor.registry.Remove(originalID)
		raw, err := json.Marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		supervisor.rosterMu.Lock()
		supervisor.roster.WriteSeeded(raw, false)
		supervisor.rosterMu.Unlock()
		outcome, found := supervisor.wakeRosterSession(context.Background(), originalID)
		if !found || outcome.Kind != WakeOutcomeWoken || outcome.Resident.WorkerID != originalID {
			t.Fatalf("roster wake did not reuse %s: found=%v outcome=%+v", originalID, found, outcome)
		}
	})
	run("goals-restart", "reopen keeps active id across restart", func(t *testing.T) {
		f.t = t
		original := create("stable-restart-id", nil)
		dormant := create("stable-dormant-id", nil)
		path, originalID := original["sessionFile"].(string), id(original)
		dormantPath, dormantID := dormant["sessionFile"].(string), id(dormant)
		logPath := supervisor.log.Path
		before, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		var releaseAdoption func()
		restartAfterPrepared(t, stop, func(next *Supervisor) {
			releaseAdoption = next.registry.AdoptionGuard(originalID)
		})
		requestID := "reopen-during-adoption"
		if err := f.enc.Encode(map[string]any{"type": "command", "id": requestID, "protocol": map[string]any{"name": "beehive.daemon", "version": 7}, "command": map[string]any{"type": "create", "sessionPath": path, "config": map[string]any{"provider": "openai", "model": "text"}}}); err != nil {
			releaseAdoption()
			t.Fatal(err)
		}
		releaseAdoption()
		var reply map[string]any
		for {
			if err := f.dec.Decode(&reply); err != nil {
				t.Fatal(err)
			}
			if reply["id"] == requestID {
				break
			}
		}
		if reply["success"] != true {
			t.Fatalf("reopen failed: %#v", reply)
		}
		reopened := reply["data"].(map[string]any)
		if got := id(reopened); got != originalID {
			t.Fatalf("reopen changed active id: got %s, want %s", got, originalID)
		}
		deadline := time.NewTimer(15 * time.Second)
		defer deadline.Stop()
		var bootLog string
		for {
			contents, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			if len(contents) >= len(before) {
				bootLog = string(contents[len(before):])
			}
			if strings.Contains(bootLog, "boot adoption settled:") {
				break
			}
			select {
			case <-deadline.C:
				t.Fatal("boot adoption did not settle")
			case <-time.After(10 * time.Millisecond):
			}
		}
		if strings.Contains(bootLog, "could not adopt worker "+originalID) {
			t.Fatalf("boot adoption failed for reopened worker: %s", bootLog)
		}
		if got := id(reopen(path)); got != originalID {
			t.Fatalf("reopen after boot changed active id: got %s, want %s", got, originalID)
		}
		if got := id(reopen(dormantPath)); got != dormantID {
			t.Fatalf("dormant reopen after boot changed active id: got %s, want %s", got, dormantID)
		}
		descriptors, err := LoadDescriptors(supervisor.descriptorDir, socket)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, descriptor := range descriptors {
			if CanonicalSessionPath(descriptor.SessionFile) == CanonicalSessionPath(path) {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("session has %d worker descriptors, want 1", count)
		}
	})
	run("goals-restart", "concurrent wake and open serialize on session file", func(t *testing.T) {
		path := "concurrent-wake-open"
		writeWorkerSavedSession(t, path, "concurrent-wake-open")
		payload, err := json.Marshal(map[string]any{"sessionPath": path, "config": map[string]any{"provider": "openai", "model": "text", "cwd": dir}})
		if err != nil {
			t.Fatal(err)
		}
		command := DaemonCommand{Type: "create", Payload: payload}
		guard, err := supervisor.OpeningGuardForCreate(t.Context(), command)
		if err != nil {
			t.Fatal(err)
		}
		defer guard.Release()
		blockedCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		blocked := supervisor.launchSavedSession(blockedCtx, command, path)
		cancel()
		if blocked.Kind != WakeOutcomeFailed || !strings.Contains(blocked.Message, context.DeadlineExceeded.Error()) {
			t.Fatalf("wake bypassed in-flight session open: %+v", blocked)
		}
		guard.Release()
		start := make(chan struct{})
		woken := make(chan WakeOutcome, 1)
		type openResult struct {
			summary json.RawMessage
			err     error
		}
		opened := make(chan openResult, 1)
		go func() { <-start; woken <- supervisor.launchSavedSession(t.Context(), command, path) }()
		go func() {
			<-start
			summary, err := supervisor.HandleCreate(t.Context(), command, "test", supervisor.liveReuseOperations())
			opened <- openResult{summary, err}
		}()
		close(start)
		wake, open := <-woken, <-opened
		if wake.Kind != WakeOutcomeWoken || wake.Resident == nil || open.err != nil {
			t.Fatalf("wake=%+v open=%s err=%v", wake, open.summary, open.err)
		}
		var summary struct {
			ActiveSessionID string `json:"activeSessionId"`
		}
		if err := json.Unmarshal(open.summary, &summary); err != nil || summary.ActiveSessionID != wake.Resident.WorkerID {
			t.Fatalf("wake worker=%s open=%s err=%v", wake.Resident.WorkerID, open.summary, err)
		}
		if workers := supervisor.registry.ListBySessionFile(path); len(workers) != 1 {
			t.Fatalf("session has %d workers, want one", len(workers))
		}
	})
	f.t = t
}

// nextRequestWith skips model requests from other sessions (such as automatic turn-end notices)
// until one carries marker; it returns "" after 10 seconds.
func nextRequestWith(t *testing.T, requests chan string, marker string) string {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case body := <-requests:
			if strings.Contains(body, marker) {
				return body
			}
		case <-timer.C:
			return ""
		}
	}
}
