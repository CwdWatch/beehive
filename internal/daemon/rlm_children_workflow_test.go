package daemon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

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
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		dispatched := make(chan struct{}, 1)
		_, err := workflowCommand(ctx, func(any, time.Duration) (any, error) {
			dispatched <- struct{}{}
			return nil, nil
		}, DaemonCommand{Type: "prompt_and_wait"}, time.Second)
		synctest.Wait()
		if !errors.Is(err, context.Canceled) || len(dispatched) != 0 {
			t.Fatalf("workflow command returned %v and dispatched %d prompts, want cancellation without dispatch", err, len(dispatched))
		}
	})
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
			if err != nil || got.(map[string]any)["ok"] != true {
				t.Fatalf("result = %#v, %v", got, err)
			}
		})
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
