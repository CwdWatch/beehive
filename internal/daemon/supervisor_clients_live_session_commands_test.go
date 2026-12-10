package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/db"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestLiveReuseEffectiveState(t *testing.T) {
	worker := NewResidentWorker("worker", WorkerDescriptor{Lifecycle: "ready"}, "")
	s := &Supervisor{}
	state := s.liveReuseOperations().EffectiveState
	if got := state(worker); got != "recovering" {
		t.Fatalf("disconnected ready worker state = %q, want recovering", got)
	}
	worker.Transition(ConnectionInstalled)
	worker.Transition(SessionCreated)
	if got := state(worker); got != "ready" {
		t.Fatalf("connected ready worker state = %q, want ready", got)
	}
	s.shuttingDown.Store(true)
	if got := state(worker); got != "stopping" {
		t.Fatalf("stopping worker state = %q, want stopping", got)
	}
}

func TestDisconnectedRetryRetiresPreviousMonitorBeforeRelaunch(t *testing.T) {
	t.Setenv(RestartBackoffEnv, "1")
	dir := t.TempDir()
	s, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.OpenHome(dir); err != nil {
		t.Fatal(err)
	}
	worker := NewResidentWorker("worker", WorkerDescriptor{WorkerID: "worker", RootActiveSessionID: "worker"}, filepath.Join(DescriptorDir(dir, s.options.SocketPath), "worker.json"))
	s.registry.Insert(worker)
	synctest.Test(t, func(t *testing.T) {
		epoch := worker.monitorGeneration.Claim()
		ctx, cancel := context.WithCancel(t.Context())
		cancel() // Fail replacement before spawning a process.
		_ = s.retryLiveWorker(clientCommandContext{
			ctx: ctx, command: DaemonCommand{Type: "retry_worker", Payload: json.RawMessage(`{"activeSessionId":"worker"}`)},
		})
		// The failed replacement continues the retry's monitor generation.
		// Fence that monitor before leaving.
		got := worker.monitorGeneration.Claim()
		s.shuttingDown.Store(true)
		synctest.Wait()
		time.Sleep(time.Millisecond) // Advance the simulated restart timer before exiting the bubble.
		if want := epoch + 2; got != want {
			t.Fatalf("next epoch = %d, want %d after retry and failed-relaunch monitor", got, want)
		}
	})
}

type supersedeOnErrContext struct {
	context.Context
	supersede func()
}

func (c supersedeOnErrContext) Err() error {
	c.supersede()
	return context.Canceled
}

func TestSupersededManualRetryRelaunchDoesNotReclaimMonitor(t *testing.T) {
	dir := t.TempDir()
	s, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewResidentWorker("worker", WorkerDescriptor{WorkerID: "worker"}, filepath.Join(dir, "worker.json"))
	epoch := worker.monitorGeneration.Claim() // manual retry
	var newOwner uint64
	ctx := supersedeOnErrContext{Context: t.Context(), supersede: func() {
		newOwner = worker.monitorGeneration.Claim()
		worker.MarkSpawnedAt(123)
	}}
	_ = s.RelaunchSupervised(ctx, worker, epoch)
	if newOwner == 0 || !worker.monitorGeneration.IsCurrent(newOwner) || worker.SpawnedAtMillis() != 123 {
		t.Fatal("obsolete retry changed the newer owner's monitor or spawn time")
	}
}

func TestAbortCompactionAcknowledgesBeforeWorkerReply(t *testing.T) {
	t.Setenv("BEEHIVE_DAEMON_COMPACTION_ABORT_GRACE_MS", " 1 ")
	dir := t.TempDir()
	s, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	s.compactionJournal, err = OpenTerminalCompactionJournal(testJournalHome(t), filepath.Join(dir, "terminal-compactions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.compactionJournal.Close()
	const id = "worker"
	worker := NewResidentWorker(id, WorkerDescriptor{WorkerID: id, RootActiveSessionID: id}, "")
	requests := newWorkerRequestQueue(1)
	worker.commandChannel = requests
	worker.Transition(ConnectionInstalled)
	worker.Transition(SessionCreated)
	s.registry.Insert(worker)
	defer worker.RejectPending("test ended")
	events := make(chan json.RawMessage, 1)
	s.subscribers.register(id, "test", events)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := make(chan ClientDispatchResult, 1)
	go func() {
		connection := &clientConnection{id: "test", pause: NewClientConnectionState()}
		result <- s.DispatchClientCommand(ctx, connection, `{"type":"command","id":"abort","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"abort_compaction","activeSessionId":"worker"}}`)
	}()
	request, err := requests.receive(ctx)
	if err != nil || request.CommandType != "abort_compaction" {
		t.Fatalf("forwarded request = %+v, %v", request, err)
	}
	select {
	case reply := <-result:
		var response DaemonResponse
		if len(reply.Frames) != 1 || json.Unmarshal(reply.Frames[0], &response) != nil || !response.Success {
			t.Fatalf("unexpected abort response: %s", reply.Frames)
		}
	case <-ctx.Done():
		t.Fatal("abort response waited for the worker reply")
	}
	worker.ResolvePending(request.RequestID, WorkerReply{Typed: &DaemonResponse{Type: "abort_compaction"}})
	select {
	case raw := <-events:
		var frame struct{ Event struct{ Type, Reason string } }
		if json.Unmarshal(raw, &frame) != nil || frame.Event.Type != "compaction_end" || frame.Event.Reason != "manual" {
			t.Fatalf("unexpected fallback event: %s", raw)
		}
	case <-ctx.Done():
		t.Fatal("supervisor ignored the compaction abort grace override")
	}
}

func TestLiveSessionStageLeavesOrdinaryPromptToGenericRouter(t *testing.T) {
	request := clientCommandContext{
		envelope: ParsedDaemonCommand{ID: "prompt-1", Type: "prompt"},
		command:  DaemonCommand{Type: "prompt", Payload: json.RawMessage(`{"activeSessionId":"session-1"}`)},
	}
	result, handled := (&Supervisor{}).executeLiveSessionClientCommand(request)
	if handled || len(result.Frames) != 0 {
		t.Fatalf("ordinary prompt was consumed by live-session stage: handled=%v result=%+v", handled, result)
	}
}

func TestDispatchClientCommandRejectsNonStringAdmissionID(t *testing.T) {
	s := &Supervisor{}
	connection := &clientConnection{id: "conn", pause: NewClientConnectionState()}
	result := s.DispatchClientCommand(context.Background(), connection, `{"type":"command","id":"prompt-1","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"prompt","activeSessionId":"session-1","message":"hi","admissionId":3}}`)
	if len(result.Frames) != 1 {
		t.Fatalf("malformed admission response = %#v", result)
	}
	var response map[string]any
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if response["type"] != "response" || response["command"] != "prompt" || response["error"] != "Invalid daemon command: malformed prompt command" {
		t.Fatalf("malformed admission response = %#v", response)
	}
}

func TestClientPromptAdmissionOnlyReadsPromptInput(t *testing.T) {
	cases := []struct {
		name, commandType, payload, wantID string
		want                               bool
		wantErr                            bool
	}{
		{name: "prompt", commandType: "prompt", payload: `{"admissionId":"a1"}`, wantID: "a1", want: true},
		{name: "prompt_and_wait", commandType: "prompt_and_wait", payload: `{"admissionId":"a2"}`, wantID: "a2", want: true},
		{name: "other command", commandType: "steer", payload: `{"admissionId":"a3"}`},
		{name: "null admission", commandType: "prompt", payload: `{"admissionId": null }`},
		{name: "non-string admission", commandType: "prompt", payload: `{"admissionId": 3}`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, ok, err := clientPromptAdmission(tc.commandType, json.RawMessage(tc.payload))
			if (err != nil) != tc.wantErr {
				t.Fatalf("clientPromptAdmission(%q, %s) error = %v, wantErr=%v", tc.commandType, tc.payload, err, tc.wantErr)
			}
			if err == nil && (id != tc.wantID || ok != tc.want) {
				t.Fatalf("clientPromptAdmission(%q, %s) = (%q, %v), want (%q, %v)", tc.commandType, tc.payload, id, ok, tc.wantID, tc.want)
			}
		})
	}
}

func TestCancelPromptAdmissionAllowsSlowWorkerReply(t *testing.T) {
	dir := t.TempDir()
	s, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewResidentWorker("worker", WorkerDescriptor{WorkerID: "worker", RootActiveSessionID: "worker"}, "")
	requests := newWorkerRequestQueue(1)
	worker.commandChannel = requests
	worker.Transition(ConnectionInstalled)
	worker.Transition(SessionCreated)
	s.registry.Insert(worker)
	connection := &clientConnection{pause: NewClientConnectionState()}
	table := &connection.pause.PromptAdmissions
	if err := table.Register("worker", "pending"); err != nil {
		t.Fatal(err)
	}
	table.updateResolvedWorker(promptAdmissionKey("worker", "pending"), "worker")
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		result := make(chan ClientDispatchResult, 1)
		go func() {
			result <- s.cancelLivePromptAdmission(clientCommandContext{
				ctx: ctx, connection: connection,
				envelope: ParsedDaemonCommand{ID: "cancel", Type: "cancel_prompt_admission"},
				command:  DaemonCommand{Type: "cancel_prompt_admission", Payload: json.RawMessage(`{"activeSessionId":"worker","admissionId":"pending"}`)},
			})
		}()
		request, err := requests.receive(ctx)
		if err != nil || request.CommandType != "cancel_prompt_admission" {
			t.Fatalf("worker request = %+v, %v", request, err)
		}
		time.Sleep(6 * time.Second) // Advance simulated time past the former deadline.
		worker.ResolvePending(request.RequestID, WorkerReply{Typed: &DaemonResponse{Success: true, Data: map[string]any{"status": "cancelled"}}})
		reply := <-result
		var response DaemonResponse
		if len(reply.Frames) != 1 || json.Unmarshal(reply.Frames[0], &response) != nil || !response.Success {
			t.Fatalf("cancellation relayed a failure: %s", reply.Frames)
		}
	})
}

func TestCancelWaitingPromptAdmissionBeforeWorkerRoute(t *testing.T) {
	connection := &clientConnection{pause: NewClientConnectionState()}
	if err := connection.pause.PromptAdmissions.Register("session-1", "admission-1"); err != nil {
		t.Fatal(err)
	}
	request := clientCommandContext{
		envelope: ParsedDaemonCommand{ID: "cancel-1", Type: "cancel_prompt_admission"},
		command: DaemonCommand{
			Type:    "cancel_prompt_admission",
			Payload: json.RawMessage(`{"activeSessionId":"session-1","admissionId":"admission-1"}`),
		},
		connection: connection,
	}
	result := (&Supervisor{}).cancelLivePromptAdmission(request)
	if len(result.Frames) != 1 {
		t.Fatalf("expected one cancellation response, got %d frames", len(result.Frames))
	}
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success || response.Data.Status != "cancelled" {
		t.Fatalf("waiting admission cancellation = %+v, want success/cancelled", response)
	}
	admission, ok := connection.pause.PromptAdmissions.Status("session-1", "admission-1")
	if !ok || admission.Status != AdmissionCancelled {
		t.Fatalf("admission after cancellation = %+v, %v", admission, ok)
	}
}
