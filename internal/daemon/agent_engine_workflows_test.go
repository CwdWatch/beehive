package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestWorkflowHostCreateRequiresLoadableDefinition(t *testing.T) {
	dir := t.TempDir()
	engine := &AgentSessionEngine{children: NewSupervisorChildSessions(nil, dir, "parent", ""), lifecycle: NewEngineLifecycle(dir)}
	var handlers core.HostRequestHandlers
	engine.registerWorkflowHostHandlers(&handlers, "parent")
	create, _ := handlers.Get("rlm.workflows.create")
	describe, _ := handlers.Get("rlm.workflows.describe")
	for _, tc := range []struct{ name, definition string }{
		{"missing", `{"version":1,"model":"test/local","prompt":"Check","outputFields":{}}`},
		{"null-fields", `{"version":1,"model":"test/local","prompt":"Check","inputFields":null,"outputFields":{}}`},
		{"unknown", `{"version":1,"model":"test/local","prompt":"Check","inputFields":{},"outputFields":{},"unexpected":true}`},
		{"context", `{"version":1,"model":"test/local","prompt":"Check","inputFields":{},"outputFields":{},"context":{}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := fmt.Sprintf(`{"name":%q,"definition":%s}`, tc.name, tc.definition)
			if _, err := create(core.HostRequestPayload{Data: json.RawMessage(request)}); err == nil {
				t.Fatal("expected invalid definition to be rejected")
			}
		})
	}
	request := `{"name":"valid","definition":{"version":1,"model":"test/local","prompt":"Check","inputFields":{},"outputFields":{}}}`
	if _, err := create(core.HostRequestPayload{Data: json.RawMessage(request)}); err != nil {
		t.Fatal(err)
	}
	if _, err := describe(core.HostRequestPayload{Data: json.RawMessage(`{"name":"valid"}`)}); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowHostRunPreservesNumbers(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "fixture")
	dir := t.TempDir()
	socketDir, err := os.MkdirTemp("/dev/shm", "wf-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(socketDir) })
	listener, err := net.Listen("unix", filepath.Join(socketDir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	fields := core.Fields{"value": {Kind: core.FieldInteger, Required: true}, "nested": {Kind: core.FieldObject, Required: true}}
	if err := core.CreateWorkflow(dir, "fixture", core.Workflow{Version: 1, Model: "openai/gpt-4", Prompt: "fixture", InputFields: fields, OutputFields: fields}); err != nil {
		t.Fatal(err)
	}
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), dir, "parent", "")
	parent := filepath.Join(dir, "parent.jsonl")
	host.SetIdentity(ParentIdentity{CWD: &dir, SessionFile: &parent, RLMMaxDepth: 3})
	engine := &AgentSessionEngine{children: host, lifecycle: NewEngineLifecycle(dir)}
	var handlers core.HostRequestHandlers
	engine.registerWorkflowHostHandlers(&handlers, "parent")
	handler, ok := handlers.Get("rlm.workflows.run")
	if !ok {
		t.Fatal("missing handler")
	}
	prompts := make(chan string, 1)
	serverErr := make(chan error, 1)
	go func() {
		sessionFile := ""
		for range 4 {
			conn, err := listener.Accept()
			if err != nil {
				serverErr <- err
				return
			}
			fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			var envelope struct {
				Command struct {
					Type        string `json:"type"`
					SessionPath string `json:"sessionPath"`
					Message     string `json:"message"`
				} `json:"command"`
			}
			if err := json.NewDecoder(conn).Decode(&envelope); err != nil {
				conn.Close()
				serverErr <- err
				return
			}
			switch envelope.Command.Type {
			case "create":
				sessionFile = envelope.Command.SessionPath
				reply, _ := json.Marshal(map[string]any{"id": "link-1", "success": true, "data": map[string]any{"activeSessionId": "worker", "sessionFile": sessionFile}})
				fmt.Fprintln(conn, string(reply))
			case "prompt_and_wait":
				prompts <- envelope.Command.Message
				answer := `{"value":9007199254740993,"nested":{"n":9007199254740995}}`
				log, _ := json.Marshal(map[string]any{"type": "message", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": answer}})
				transcripts, err := core.TranscriptsForHome(dir)
				if err == nil {
					id := core.SessionIDFromRef(sessionFile)
					err = transcripts.Replace(context.Background(), id, `{"type":"session","id":"`+id+`","timestamp":"t","cwd":"/"}`, []string{string(log)})
				}
				if err != nil {
					conn.Close()
					serverErr <- err
					return
				}
				fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
			case "wait_for_idle", "kill":
				fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
			default:
				conn.Close()
				serverErr <- fmt.Errorf("unexpected command %s", envelope.Command.Type)
				return
			}
			conn.Close()
		}
		serverErr <- nil
	}()
	result, err := handler(core.HostRequestPayload{Data: json.RawMessage(`{"name":"fixture","input":{"nested":{"z":2,"a":1,"n":9007199254740995},"value":9007199254740993}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-serverErr; err != nil {
		t.Fatal(err)
	}
	prompt := <-prompts
	if !strings.Contains(prompt, `"data":{"nested":{"z":2,"a":1,"n":9007199254740995},"value":9007199254740993}`) {
		t.Fatalf("input lost precision in prompt: %s", prompt)
	}
	if string(result) != `{"output":{"value":9007199254740993,"nested":{"n":9007199254740995}}}` {
		t.Fatalf("output = %s", result)
	}
}

func TestTargetedWorkflowHostPreservesOutputOrderAndNumbers(t *testing.T) {
	dir := t.TempDir()
	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	link := NewSupervisorLink(listener.Addr().String())
	host := NewSupervisorChildSessions(link, dir, "parent", "")
	engine := &AgentSessionEngine{children: host, link: link, lifecycle: NewEngineLifecycle(dir)}
	var handlers core.HostRequestHandlers
	engine.registerWorkflowHostHandlers(&handlers, "parent")
	handler, _ := handlers.Get("rlm.workflows.run")
	done := make(chan error, 1)
	go func() {
		for _, response := range []string{`{"id":"link-1","success":true,"data":{"runId":"r"}}`, `{"id":"link-1","success":true,"data":{"state":"completed","output":{"z":9007199254740993,"a":{"y":2,"b":1}}}}`} {
			conn, err := listener.Accept()
			if err != nil {
				done <- err
				return
			}
			_, err = fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			if err == nil {
				var v json.RawMessage
				err = json.NewDecoder(conn).Decode(&v)
			}
			if err == nil {
				_, err = fmt.Fprintln(conn, response)
			}
			conn.Close()
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	result, err := handler(core.HostRequestPayload{Data: json.RawMessage(`{"name":"fixture","input":{},"targetSession":"other"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if string(result) != `{"output":{"z":9007199254740993,"a":{"y":2,"b":1}}}` {
		t.Fatalf("output = %s", result)
	}
}

func TestWorkflowHostRejectsOutOfRangeEnvelopeNumbers(t *testing.T) {
	dir := t.TempDir()
	link := NewSupervisorLink(filepath.Join(dir, "missing"))
	host := NewSupervisorChildSessions(link, dir, "parent", "")
	engine := &AgentSessionEngine{children: host, link: link, lifecycle: NewEngineLifecycle(dir)}
	var handlers core.HostRequestHandlers
	engine.registerWorkflowHostHandlers(&handlers, "parent")
	handler, ok := handlers.Get("rlm.workflows.run")
	if !ok {
		t.Fatal("missing handler")
	}
	for _, target := range []string{"", `,"targetSession":"other"`} {
		for _, metadata := range []string{`,"extra":{"n":1e400}`, `,"extra":1e400,"extra":1`} {
			request := `{"name":"fixture","input":{}` + target + metadata + `}`
			_, err := handler(core.HostRequestPayload{Data: json.RawMessage(request)})
			if err == nil || !strings.Contains(err.Error(), "invalid workflow request number") {
				t.Errorf("request %s: got %v", request, err)
			}
		}
	}
}
