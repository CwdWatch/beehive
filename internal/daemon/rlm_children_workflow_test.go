package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestWorkflowCancellationDuringCreateRetainsCleanup(t *testing.T) {
	for _, failKill := range []bool{false, true} {
		t.Run(fmt.Sprintf("killFailure=%t", failKill), func(t *testing.T) {
			testWorkflowCancellationDuringCreate(t, failKill)
		})
	}
}

func testWorkflowCancellationDuringCreate(t *testing.T, failKill bool) {
	t.Setenv("OPENAI_API_KEY", "fixture")
	dir := t.TempDir()
	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := core.CreateWorkflow(dir, "fixture", core.Workflow{Version: 1, Model: "openai/gpt-4", Prompt: "fixture", InputFields: core.Fields{}, OutputFields: core.Fields{}}); err != nil {
		t.Fatal(err)
	}
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), dir, "parent", "")
	parent := filepath.Join(dir, "parent.jsonl")
	host.SetIdentity(ParentIdentity{CWD: &dir, SessionFile: &parent, RLMMaxDepth: 3})
	created := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	commands := make(chan string, 2)
	serverErr := make(chan error, 1)
	go func() {
		for range 2 {
			conn, err := listener.Accept()
			if err != nil {
				serverErr <- err
				return
			}
			fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			var env struct {
				Command struct {
					Type        string `json:"type"`
					SessionPath string `json:"sessionPath"`
				} `json:"command"`
			}
			if err := json.NewDecoder(conn).Decode(&env); err != nil {
				conn.Close()
				serverErr <- err
				return
			}
			commands <- env.Command.Type
			if env.Command.Type == "create" {
				close(created)
				<-release
				reply, _ := json.Marshal(map[string]any{"id": "link-1", "success": true, "data": map[string]any{"activeSessionId": "worker", "sessionFile": env.Command.SessionPath}})
				fmt.Fprintln(conn, string(reply))
			} else if failKill {
				fmt.Fprintln(conn, `{"id":"link-1","success":false,"error":"kill refused"}`)
			} else {
				fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
			}
			conn.Close()
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { _, err := host.RunWorkflow(ctx, "fixture", map[string]any{}); result <- err }()
	select {
	case <-created:
	case err := <-result:
		t.Fatalf("admission failed: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("create not sent")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not return while create was pending")
	}
	if !host.hasActiveWorkflows() {
		t.Fatal("pending create lost cleanup ownership")
	}
	close(release)
	select {
	case cmd := <-commands:
		if cmd != "create" {
			t.Fatalf("first command %s", cmd)
		}
	case err := <-serverErr:
		t.Fatal(err)
	}
	select {
	case cmd := <-commands:
		if cmd != "kill" {
			t.Fatalf("after cancellation sent %s, want kill", cmd)
		}
	case err := <-serverErr:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("cleanup not sent")
	}
	err = host.cancelAndWaitWorkflows(t.Context())
	if failKill && (err == nil || !strings.Contains(err.Error(), "kill refused")) {
		t.Fatalf("cleanup error = %v, want kill failure", err)
	}
	if !failKill && err != nil {
		t.Fatal(err)
	}
}

func TestClosingParentWaitsForWorkflowCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host := NewSupervisorChildSessions(nil, "", "parent", "")
		engine := &AgentSessionEngine{children: host}
		ctx, finish, err := host.registerWorkflow(t.Context(), "active")
		if err != nil {
			t.Fatal(err)
		}
		closed := make(chan error, 1)
		go func() { closed <- engine.CloseRlmChildren(string(ChildCloseReplaced)) }()
		synctest.Wait()
		cancelled := errors.Is(ctx.Err(), context.Canceled)
		returnedEarly := len(closed) != 0
		_, finishLate, admissionErr := host.registerWorkflow(t.Context(), "late")
		if finishLate != nil {
			finishLate()
		}
		finish()
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		if !cancelled || returnedEarly || admissionErr == nil {
			t.Fatalf("parent close: cancelled=%t, returned early=%t, late admission error=%v", cancelled, returnedEarly, admissionErr)
		}
	})
}

func TestCancelledWorkflowDoesNotDispatchChildPrompt(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	link := linkClient{conn: client, reader: bufio.NewReader(client)}
	_, err := link.request(ctx, DaemonCommand{Type: "prompt_and_wait"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("workflow command error = %v, want cancellation", err)
	}
}

func TestWorkflowEffortValidatesRequestedAndInherits(t *testing.T) {
	low := "low"
	selected, err := WorkflowEffort(nil, &low, "subagents.effort")
	if err != nil || selected != &low {
		t.Fatalf("inherited effort = %v, %v; want %q", selected, err, low)
	}
	invalid := "turbo"
	if _, err := WorkflowEffort(&invalid, nil, "effort"); err == nil {
		t.Fatal("invalid requested effort was accepted")
	}
}

func TestParseWorkflowSessionResultUsesFinalAnswerAndValidatesContract(t *testing.T) {
	fields := core.Fields{"ok": {Kind: core.FieldBoolean, Required: true}}
	cases := []struct {
		name, log string
		wantErr   string
	}{
		{name: "success", log: `{"type":"message","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"{\"ok\":true}"}]}}`},
		{name: "string content", log: `{"type":"message","message":{"role":"assistant","stopReason":"stop","content":"{\"ok\":true}"}}`},
		{name: "multiple text blocks", log: `{"type":"message","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"{\"ok\":"},{"type":"text","text":"true}"}]}}`},
		{name: "wrong role", log: `{"type":"message","message":{"role":"user"}}`, wantErr: "no final assistant"},
		{name: "non-final stop", log: `{"type":"message","message":{"role":"assistant","stopReason":"length"}}`, wantErr: "did not finish"},
		{name: "invalid contract", log: `{"type":"message","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"{}"}]}}`, wantErr: "missing required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseWorkflowSessionResult([]byte(tc.log), fields)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			encoded, marshalErr := json.Marshal(got)
			if err != nil || marshalErr != nil || string(encoded) != `{"ok":true}` {
				t.Fatalf("result = %s, %v, marshal: %v", encoded, err, marshalErr)
			}
		})
	}
}

func TestWorkflowSessionResultNumericJSONParity(t *testing.T) {
	fields := core.Fields{"value": {Kind: core.FieldNumber, Required: true}}
	for _, tc := range []struct {
		answer, want string
		reject       bool
	}{
		{`{"value":1e400,"value":1}`, "", true},
		{`{"value":-0}`, `{"value":-0.0}`, false},
		{`{"value":18446744073709551616}`, `{"value":1.8446744073709552e+19}`, false},
	} {
		message, _ := json.Marshal(map[string]any{"type": "message", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": tc.answer}})
		got, err := ParseWorkflowSessionResult(message, fields)
		if tc.reject {
			if err == nil {
				t.Errorf("accepted %s", tc.answer)
			}
			continue
		}
		encoded, marshalErr := json.Marshal(got)
		if err != nil || marshalErr != nil || string(encoded) != tc.want {
			t.Errorf("%s: got %s, err %v, marshal %v; want %s", tc.answer, encoded, err, marshalErr, tc.want)
		}
	}
}

func TestWorkflowSessionResultPreservesOutputOrder(t *testing.T) {
	fields := core.Fields{"z": {Kind: core.FieldObject, Required: true}, "a": {Kind: core.FieldNumber, Required: true}}
	log := `{"type":"message","message":{"role":"assistant","stopReason":"stop","content":"{\"z\":{\"b\":2,\"a\":1},\"a\":3}"}}`
	result, err := ParseWorkflowSessionResult([]byte(log), fields)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil || string(encoded) != `{"z":{"b":2,"a":1},"a":3}` {
		t.Fatalf("output = %s, err = %v", encoded, err)
	}
	worker := &Worker{Core: NewSessionCore("session")}
	worker.Core.Generation = "session"
	worker.Core.Store = NewSessionFile(t.TempDir(), nil, 0)
	registry := NewWorkflowRunRegistry()
	id, _ := registry.Begin("session", "fixture", json.RawMessage(`{}`))
	workflowTask{w: worker, runs: registry, session: "session", runID: id, name: "fixture"}.complete(result, nil)
	var details struct {
		Output json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(worker.Core.Store.Entries[0].Fields["details"], &details); err != nil || string(details.Output) != string(encoded) {
		t.Fatalf("persisted output = %s, err = %v", details.Output, err)
	}
	status, _ := registry.Status(id)
	var envelope struct {
		Output json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(status, &envelope); err != nil || string(envelope.Output) != string(encoded) {
		t.Fatalf("status output = %s, err = %v", envelope.Output, err)
	}
}

func TestWorkflowMessageTextJoinsTextBlocks(t *testing.T) {
	message := map[string]any{"content": []any{
		map[string]any{"type": "text", "text": "first"},
		map[string]any{"type": "text", "text": "second"},
	}}
	if got := workflowMessageText(message); got != "first second" {
		t.Fatalf("text = %q, want %q", got, "first second")
	}
}

func TestWorkflowTurnErrorSanitizesRefusal(t *testing.T) {
	err := WorkflowTurnError(coreError("Response blocked by provider safety filters"))
	if err == nil || err.Error() != "Workflow stopped by a safety guardrail; no result is available." {
		t.Fatalf("refusal error = %v", err)
	}
}

type coreError string

func (e coreError) Error() string { return string(e) }

func TestWorkflowRunLifecycleCancelsAndWaitsPerHost(t *testing.T) {
	host := NewSupervisorChildSessions(nil, "", "", "")
	runCtx, finish, err := host.registerWorkflow(context.Background(), "active")
	if err != nil {
		t.Fatal(err)
	}
	if !host.hasActiveWorkflows() {
		t.Fatal("active workflow was not recorded")
	}
	waited := make(chan error, 1)
	go func() { waited <- host.cancelAndWaitWorkflows(context.Background()) }()
	select {
	case <-runCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("workflow was not cancelled")
	}
	finish()
	if err := <-waited; err != nil {
		t.Fatal(err)
	}
	if host.hasActiveWorkflows() {
		t.Fatal("finished workflow remains active")
	}
	if _, _, err := host.registerWorkflow(context.Background(), "closed"); err == nil {
		t.Fatal("closed workflow host accepted a new run")
	}
}
