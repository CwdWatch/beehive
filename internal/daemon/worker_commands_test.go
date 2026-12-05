package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestWorkerAbortBashCancelsCurrentRun(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	worker.Core.Created = true
	runCtx, ok := worker.userBash.Claim()
	if !ok {
		t.Fatal("could not claim user bash")
	}
	defer worker.userBash.Release()

	response := worker.DispatchCommand(context.Background(), "abort_bash", nil)
	if !response.Success {
		t.Fatalf("abort_bash failed: %v", response.Error)
	}
	select {
	case <-runCtx.Done():
	default:
		t.Fatal("abort_bash did not cancel the active run")
	}
}

func TestWorkerCommandRouting(t *testing.T) {
	cases := map[string]WorkerCommandHandler{
		"create":           WorkerHandlerHandleCreate,
		"prompt":           WorkerHandlerHandlePrompt,
		"prompt_and_wait":  WorkerHandlerHandlePrompt,
		"set_session_name": WorkerHandlerHandleRename,
		"list_kernel_bash": WorkerHandlerHandleKernelBashActivity,
		"heartbeat_update": WorkerHandlerHandleHeartbeatUpdate,
	}
	for command, want := range cases {
		got, ok := RouteWorkerCommand(command)
		if !ok || got != want {
			t.Errorf("RouteWorkerCommand(%q) = (%q, %v), want (%q, true)", command, got, ok, want)
		}
	}
	if got, ok := RouteWorkerCommand("not_a_worker_command"); ok {
		t.Fatalf("unknown command routed to %q", got)
	}
	if len(workerCommandHandlers) != 110 {
		t.Fatalf("routing table has %d commands, want all 110 worker commands", len(workerCommandHandlers))
	}
}

func TestClearedAgentMessageBounceHonorsRuneLimit(t *testing.T) {
	got := clearedAgentMessageBounceText(strings.Repeat("界", 20000), strings.Repeat("文", 20000))
	if utf8.RuneCountInString(got) != defaultAgentMessageMaxChars || !strings.HasPrefix(got, "Your agent message was cleared from ") {
		t.Fatalf("invalid bounded notice (%d runes)", utf8.RuneCountInString(got))
	}
}
func TestTranscriptPageReadsHistory(t *testing.T) {
	cases := []struct {
		name string
		page string
		want bool
	}{
		{name: "tail", page: `{"from":"end","limit":10}`, want: false},
		{name: "older end page", page: `{"from":"end","before":"entry-2","limit":10}`, want: true},
		{name: "start page", page: `{"from":"start","limit":10}`, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page := transcriptPage(json.RawMessage(`{"page":` + tc.page + `}`))
			if page == nil || page.ReadsHistory() != tc.want {
				t.Fatalf("page = %#v, ReadsHistory want %v", page, tc.want)
			}
		})
	}
}

func TestWorkflowContextCompactionWire(t *testing.T) {
	raw := workflowContextCompaction("summary", "repair")
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil || v["firstKeptEntryId"] != "" || v["customInstructions"] != "Context rewritten by workflow repair" {
		t.Fatalf("unexpected record: %s", raw)
	}
}
