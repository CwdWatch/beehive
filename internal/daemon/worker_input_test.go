package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestPublishedInputReadCommandsDoNotWaitForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = NewSessionFile(t.TempDir(), nil, 0)
		core.setQueue(LaneSteering, []QueuedItem{{Message: "queued"}})
	})
	for name, read := range map[string]func() DaemonResponse{
		"queue":     worker.HandleGetQueue,
		"header":    worker.HandleGetSessionHeader,
		"last text": worker.HandleGetLastAssistantText,
		"stats":     worker.HandleGetSessionStats,
	} {
		t.Run(name, func(t *testing.T) {
			release := worker.holdSessionLoopForTest(t)
			done := make(chan DaemonResponse, 1)
			go func() { done <- read() }()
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
				t.Fatal("read waited for busy session loop")
			}
			if !response.Success {
				t.Fatal(responseError(response))
			}
		})
	}
}

func TestPublishedSessionStatsRetainsWindowSummary(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.SetWindowView(SessionWindowView{OlderPathStats: json.RawMessage(`{"total_messages":3,"user_messages":2,"input":8,"cost":0}`)})
	want := SessionStats(store, nil)
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = store
	})
	response := worker.HandleGetSessionStats()
	if !response.Success {
		t.Fatal(responseError(response))
	}
	if got := map[string]any(response.Data.(sessionStatsWire)); !reflect.DeepEqual(got, want) {
		t.Fatalf("stats: got %#v, want %#v", got, want)
	}
}

func TestInputSettingMutationsWaitForSessionLoop(t *testing.T) {
	commands := map[string]func(*Worker) DaemonResponse{
		"queue mode": func(w *Worker) DaemonResponse {
			return w.HandleSetQueueMode("set_steering_mode", json.RawMessage(`{"mode":"all"}`))
		},
		"auto compaction": func(w *Worker) DaemonResponse { return w.HandleSetAutoCompaction(json.RawMessage(`{"enabled":true}`)) },
		"abort retry":     func(w *Worker) DaemonResponse { return w.HandleAbortRetry() },
		"warning":         func(w *Worker) DaemonResponse { return w.HandleMarkAnthropicWarningShown() },
	}
	for name, command := range commands {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			worker := NewWorker(WorkerConfig{AgentDir: dir}, nil)
			worker.mutateCoreForTest(t, func(core *SessionCore) {
				core.Created = true
				core.CWD = dir
				core.Store = NewSessionFile(dir, nil, 0)
			})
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
			done := make(chan DaemonResponse, 1)
			go func() { done <- command(worker) }()
			var early bool
			var response DaemonResponse
			select {
			case response = <-done:
				early = true
			case <-time.After(200 * time.Millisecond):
			}
			close(unblock)
			if err := <-barrier; err != nil {
				t.Fatal(err)
			}
			if !early {
				response = <-done
			}
			cancel()
			<-loop.stopped
			if early {
				t.Fatal("setting mutation bypassed session loop")
			}
			if !response.Success {
				t.Fatal(responseError(response))
			}
		})
	}
}

func TestResumeQueueWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.QueuedInputSuspended = true
		core.setQueue(LaneSteering, []QueuedItem{{Message: "queued"}})
	})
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
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleResumeQueue() }()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("queue resume bypassed session loop")
	}
	if !response.Success {
		t.Fatal(responseError(response))
	}
}

func TestRenameWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = NewSessionFile(t.TempDir(), nil, 0)
	})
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
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleRename("rename", json.RawMessage(`{"name":"new"}`)) }()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("rename bypassed session loop")
	}
	if !response.Success {
		t.Fatal(responseError(response))
	}
}

func TestClearQueueWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.setQueue(LaneSteering, []QueuedItem{{Message: "queued"}})
	})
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
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleClearQueue() }()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("queue clear bypassed session loop")
	}
	if !response.Success {
		t.Fatal(responseError(response))
	}
}

func TestAbortMutationWaitsForSessionLoop(t *testing.T) {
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
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleAbort() }()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("abort mutation bypassed session loop")
	}
	if !response.Success {
		t.Fatal(responseError(response))
	}
}

func TestCancelPromptAdmissionWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	setCreatedForTest(worker)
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
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleCancelPromptAdmission(json.RawMessage(`{"admissionId":"missing"}`)) }()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("prompt cancellation bypassed session loop")
	}
	if !response.Success {
		t.Fatal(responseError(response))
	}
}

func TestQueueAdmissionWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	setCreatedForTest(worker)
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
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleQueue(json.RawMessage(`{"message":"queued"}`), LaneSteering) }()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("queue admission bypassed session loop")
	}
	if !response.Success {
		t.Fatal(responseError(response))
	}
}

func TestPromptAdmissionWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	setCreatedForTest(worker)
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
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandlePrompt(json.RawMessage(`{"message":"queued"}`), false) }()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("prompt admission bypassed session loop")
	}
	if !response.Success {
		t.Fatal(responseError(response))
	}
}

func TestAgentDeliveryQueueMutationWaitsForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "receiver"}, nil)
	setCreatedForTest(worker)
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
	done := make(chan DaemonResponse, 1)
	go func() {
		done <- worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":"hello","sender":{"activeSessionId":"sender"}}`))
	}()
	var response DaemonResponse
	early := false
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("agent delivery mutated queue outside session loop")
	}
	if !response.Success {
		t.Fatal(responseError(response))
	}
}

func TestTranscriptReadCommandsDoNotWaitForSessionLoop(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"hello"}`), "")
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = store
	})
	for name, read := range map[string]func() DaemonResponse{
		"messages": func() DaemonResponse { return worker.HandleGetMessages(json.RawMessage(`{}`)) },
		"session messages": func() DaemonResponse {
			return worker.HandleGetSessionMessages(json.RawMessage(`{"start":0,"limit":10}`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			release := worker.holdSessionLoopForTest(t)
			done := make(chan DaemonResponse, 1)
			go func() { done <- read() }()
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
				t.Fatal("transcript read waited for busy session loop")
			}
			if !response.Success {
				t.Fatal(responseError(response))
			}
		})
	}
}

func TestSessionMessagesUsePublishedRunningToolCalls(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.AppendMessage(json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall","id":"running","name":"test"}]}`), "")
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = store
		core.RunningToolCalls["running"] = struct{}{}
	})
	captured := worker.coreSnapshot()
	response := worker.HandleGetSessionMessages(json.RawMessage(`{"start":0,"limit":10}`))
	if !response.Success {
		t.Fatal(responseError(response))
	}
	var result struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(response.Data.(json.RawMessage), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != 0 {
		t.Fatalf("running assistant row exposed: %s", response.Data)
	}
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		delete(core.RunningToolCalls, "running")
	})
	if _, ok := captured.runningToolCalls["running"]; !ok {
		t.Fatal("published running-tool set aliased mutable core")
	}
}

func TestAgentDeliveryDistinguishesNullFromOmittedPriority(t *testing.T) {
	if _, err := ParseAgentDeliveryInput(json.RawMessage(`{"message":"hello","priority":null}`), false); err == nil {
		t.Fatal("accepted explicit null priority")
	}
	input, err := ParseAgentDeliveryInput(json.RawMessage(`{"message":"hello"}`), false)
	if err != nil || input.Priority != "default" {
		t.Fatalf("omitted priority = %q, %v", input.Priority, err)
	}
}

func TestWorkerInputPauseLeaseOwnershipAndCancellation(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "supervisor.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	type rosterReply struct {
		command map[string]any
		err     error
	}
	serverResult := make(chan rosterReply, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverResult <- rosterReply{err: err}
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err = conn.Write([]byte("{\"type\":\"daemon_hello\"}\n")); err != nil {
			serverResult <- rosterReply{err: err}
			return
		}
		line, err := bufio.NewReader(conn).ReadBytes('\n')
		if err != nil {
			serverResult <- rosterReply{err: err}
			return
		}
		var envelope struct {
			ID      string         `json:"id"`
			Command map[string]any `json:"command"`
		}
		if err = json.Unmarshal(line, &envelope); err != nil {
			serverResult <- rosterReply{err: err}
			return
		}
		response, err := json.Marshal(map[string]any{"type": "response", "id": envelope.ID, "success": true})
		if err != nil {
			serverResult <- rosterReply{err: err}
			return
		}
		if _, err = conn.Write(append(response, '\n')); err != nil {
			serverResult <- rosterReply{err: err}
			return
		}
		serverResult <- rosterReply{command: envelope.Command}
	}()
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1", SupervisorSocketPath: socketPath, Token: "token"}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	worker.rosterPushes = SpawnWorkerRosterPushQueue(worker, ctx.Done())
	setCreatedForTest(worker)
	acquired := worker.HandleAcquireSessionInputPause(json.RawMessage(`{"leaseKey":"editor","clientId":"client"}`))
	if !acquired.Success {
		t.Fatalf("acquire failed: %#v", acquired)
	}
	var lease struct {
		PauseID string `json:"pauseId"`
	}
	encodedLease, _ := json.Marshal(acquired.Data)
	if err := json.Unmarshal(encodedLease, &lease); err != nil || lease.PauseID == "" {
		t.Fatalf("lease = %#v, err=%v", lease, err)
	}
	wrongOwner := worker.HandleReleaseSessionInputPause(json.RawMessage(`{"pauseId":"` + lease.PauseID + `","clientId":"other"}`))
	if wrongOwner.Success {
		t.Fatalf("wrong owner released lease: %#v", wrongOwner)
	}
	released := worker.HandleReleaseSessionInputPause(json.RawMessage(`{"pauseId":"` + lease.PauseID + `","clientId":"client"}`))
	if !released.Success || worker.inputPauses.Paused() {
		t.Fatalf("release failed: %#v", released)
	}

	admission := "admission-1"
	worker.promptAdmissions.register(admission)
	worker.Core.Enqueue(LaneSteering, QueuedItem{Message: "pending", AdmissionID: &admission})
	cancelled := worker.HandleCancelPromptAdmission(json.RawMessage(`{"admissionId":"admission-1"}`))
	var status map[string]string
	encodedStatus, _ := json.Marshal(cancelled.Data)
	if err := json.Unmarshal(encodedStatus, &status); err != nil || status["status"] != "cancelled" || len(worker.Core.steeringItems()) != 0 {
		t.Fatalf("queued admission not cancelled: response=%#v queue=%#v err=%v", cancelled, worker.Core.steeringItems(), err)
	}
	select {
	case result := <-serverResult:
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.command["type"] != "worker_roster_delta" {
			t.Fatalf("roster command = %#v", result.command)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("timed out waiting for roster delta")
	}
}

func TestCancelOwnedQueuedPromptSettlesWaitingCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		worker := NewWorker(WorkerConfig{ActiveSessionID: "fixture"}, nil)
		worker.Core.Busy = true
		setCreatedForTest(worker)
		result := make(chan DaemonResponse, 1)
		go func() {
			result <- worker.HandlePrompt(json.RawMessage(`{"message":"queued","admissionId":"queued"}`), true)
		}()
		synctest.Wait()
		if len(worker.Core.followUpItems()) != 1 {
			t.Fatal("prompt_and_wait did not queue behind the active turn")
		}
		done := worker.Core.followUpItems()[0].Done
		cancel := worker.HandleCancelPromptAdmission(json.RawMessage(`{"admissionId":"queued","cancelOwned":true}`))
		synctest.Wait()
		if len(result) == 0 {
			// Release the stranded caller before failing the regression.
			done <- TurnSettle{Kind: TurnWithdrawn}
			<-result
			t.Fatal("canceling the queued admission left prompt_and_wait blocked")
		}
		if reply := <-result; reply.Success || reply.Error == nil || *reply.Error != "Prompt did not complete" {
			t.Fatalf("prompt_and_wait returned %+v, want cancellation failure", reply)
		}
		if !cancel.Success || len(worker.Core.followUpItems()) != 0 || worker.Core.AbortRequested {
			t.Fatalf("cancellation did not remove only the queued prompt: %+v", cancel)
		}
	})
}

func TestWithdrawnPromptAdmissionIsCleared(t *testing.T) {
	for _, operation := range []string{"abort", "clear_queue"} {
		t.Run(operation, func(t *testing.T) {
			worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
			setCreatedForTest(worker)
			if response := worker.HandlePrompt(json.RawMessage(`{"message":"pending","admissionId":"a"}`), false); !response.Success {
				t.Fatalf("prompt rejected: %+v", response)
			}
			if operation == "abort" {
				worker.HandleAbort()
			} else {
				worker.HandleClearQueue()
			}
			response := worker.HandleCancelPromptAdmission(json.RawMessage(`{"admissionId":"a","cancelOwned":true}`))
			data, _ := json.Marshal(response.Data)
			if string(data) != `{"status":"unknown"}` {
				t.Fatalf("withdrawn admission remains: %s", data)
			}
		})
	}
}

func TestClearQueueBouncesAgentMessageAndUpdatesActions(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "supervisor.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	commands := make(chan map[string]any, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("{\"type\":\"daemon_hello\"}\n"))
		line, err := bufio.NewReader(conn).ReadBytes('\n')
		if err != nil {
			return
		}
		var envelope struct {
			ID      string         `json:"id"`
			Command map[string]any `json:"command"`
		}
		if json.Unmarshal(line, &envelope) != nil {
			return
		}
		commands <- envelope.Command
		response, _ := json.Marshal(map[string]any{"type": "response", "id": envelope.ID, "success": true})
		_, _ = conn.Write(append(response, '\n'))
	}()
	worker := NewWorker(WorkerConfig{ActiveSessionID: "receiver", SupervisorSocketPath: socket}, nil)
	setCreatedForTest(worker)
	events := worker.Events.Subscribe()
	body := strings.Repeat("文", defaultAgentMessageMaxChars)
	payload, err := json.Marshal(map[string]any{"message": body, "sender": map[string]any{"activeSessionId": "sender"}})
	if err != nil {
		t.Fatal(err)
	}
	delivery := worker.HandleWorkerDeliverMessage(payload)
	if !delivery.Success {
		t.Fatalf("delivery: %+v", delivery)
	}
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("no delivery action update")
	}
	if response := worker.HandleClearQueue(); !response.Success {
		t.Fatalf("clear: %+v", response)
	}
	select {
	case command := <-commands:
		prefix := "Your agent message was cleared from receiver's queue before delivery: "
		want := map[string]any{"type": "send_message", "targetActiveSessionId": "sender", "message": prefix + strings.Repeat("文", defaultAgentMessageMaxChars-len([]rune(prefix))), "fromActiveSessionId": "receiver", "agentOrigin": true}
		if !reflect.DeepEqual(command, want) {
			t.Fatalf("bounce = %#v, want %#v", command, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no bounce")
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case frame := <-events:
			var envelope struct {
				Event struct {
					Type    string                `json:"type"`
					Actions SessionActionSnapshot `json:"actions"`
				} `json:"event"`
			}
			if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Event.Type == "session_action_update" && envelope.Event.Actions.QueuedCount == 0 {
				return
			}
		case <-timer.C:
			t.Fatal("no cleared action update")
		}
	}
}

// A new agent message resumes delivery after the previous turn was stopped.
func TestStoppedSessionStartsAgentMessages(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "stopped"}, nil)
	setCreatedForTest(worker)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.QueuedInputSuspended = true
		core.IgnoredBackgroundWakes = ignoredWakeLimit
	})
	response := worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":"report","sender":{"activeSessionId":"child"}}`))
	if !response.Success {
		t.Fatalf("delivery refused: %+v", response)
	}
	var receipt map[string]any
	if err := json.Unmarshal(response.Data.(json.RawMessage), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt["deliveryStatus"] != "delivered" {
		t.Fatalf("idle delivery receipt = %v, want delivered", receipt)
	}
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		if len(core.steeringItems()) != 1 || core.QueuedInputSuspended || core.BackgroundWakesPaused() {
			t.Errorf("steering=%d suspended=%v wakePaused=%v", len(core.steeringItems()), core.QueuedInputSuspended, core.BackgroundWakesPaused())
		}
	})
}

func TestPromptQueuedBehindBusyTurnPublishesQueue(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "busy"}, nil)
	setCreatedForTest(worker)
	worker.Core.Busy = true
	events := worker.Events.Subscribe()
	if response := worker.HandlePrompt(json.RawMessage(`{"message":"wait","streamingBehavior":"steer"}`), false); !response.Success {
		t.Fatalf("prompt: %+v", response)
	}
	select {
	case frame := <-events:
		var envelope struct {
			Event struct {
				Type    string                `json:"type"`
				Actions SessionActionSnapshot `json:"actions"`
			} `json:"event"`
		}
		if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Event.Type != "session_action_update" || !reflect.DeepEqual(envelope.Event.Actions.Steering, []string{"wait"}) {
			t.Fatalf("event = %s", frame.Payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued prompt was not published")
	}
}

func TestReceivingTargetDefaultsAndOptionalName(t *testing.T) {
	target := receivingTarget(ReceivingSessionSummary{SessionID: "session"})
	var got map[string]any
	if err := json.Unmarshal(target, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"activeSessionId": "", "sessionId": "session", "runtimeKind": "top-level"}
	if len(got) != len(want) {
		t.Fatalf("target = %s", target)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %v, want %v", key, got[key], value)
		}
	}
}

func TestAgentMessageReceiptStatusAndSender(t *testing.T) {
	target := json.RawMessage(`{"sessionId":"target"}`)
	sender := json.RawMessage(`{"sessionId":"sender"}`)
	receipt := agentMessageReceipt("id", target, "hello", LaneFollowUp, true, sender)
	var got map[string]any
	if err := json.Unmarshal(receipt, &got); err != nil {
		t.Fatal(err)
	}
	if got["deliveryStatus"] != "queued" || got["deliveryMode"] != "follow_up" || got["id"] != "id" {
		t.Fatalf("receipt = %s", receipt)
	}
	if _, ok := got["queuedAt"]; !ok {
		t.Fatalf("missing queuedAt: %s", receipt)
	}
	if _, ok := got["from"]; !ok {
		t.Fatalf("missing from: %s", receipt)
	}
}

func TestPendingAgentMessages(t *testing.T) {
	message := "hello"
	count := pendingAgentMessages(2, []QueuedItem{{AgentMessage: &message}, {}}, []QueuedItem{{AgentMessage: &message}})
	if count != 4 {
		t.Fatalf("count = %d, want 4", count)
	}
}

func TestParseCustomMessageAndPromptImages(t *testing.T) {
	row, err := parseCustomMessage(json.RawMessage(`{"role":"custom","customType":"notice","unknown":1}`))
	if err != nil || string(row) != `{"role":"custom","customType":"notice","unknown":1}` {
		t.Fatalf("row=%s err=%v", row, err)
	}
	if _, err := parseCustomMessage(json.RawMessage(`{"role":"custom"}`)); err == nil {
		t.Fatal("malformed custom row accepted")
	}
	images := parsePromptImages(json.RawMessage(`{"images":[{"type":"image","data":"abc","mimeType":"image/png"},{"type":"text","data":"x","mimeType":"x"},{"type":"image","data":"x"}]}`))
	if len(images) != 1 || images[0].Data != "abc" || images[0].MIMEType != "image/png" {
		t.Fatalf("images=%+v", images)
	}
}

func TestParseAgentDeliveryInputValidationAndSenderPrecedence(t *testing.T) {
	payload := json.RawMessage(`{"message":"hello","priority":"low","inboxOnly":true,"deliveryMode":"follow_up","sender":{"sessionName":"named","sessionId":"id"}}`)
	got, err := ParseAgentDeliveryInput(payload, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Priority != "low" || !got.InboxOnly || got.DeliveryMode != "follow_up" || got.SenderName != "named" {
		t.Fatalf("got=%+v", got)
	}
	if _, err := ParseAgentDeliveryInput(payload, true); err == nil {
		t.Fatal("paused delivery accepted")
	}
	if _, err := ParseAgentDeliveryInput(json.RawMessage(`{"message":"x","inboxOnly":true}`), false); err == nil {
		t.Fatal("non-low inbox-only accepted")
	}
}

func TestWorkerDeliveryTreatsNonObjectPayloadAsMissingMessage(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	for _, payload := range []string{`[]`, `null`, `true`, `17`, `"message"`} {
		reply := worker.HandleWorkerDeliverMessage(json.RawMessage(payload))
		if reply.Success || reply.Error == nil || *reply.Error != "Agent session message cannot be empty" {
			t.Errorf("delivery %s: %+v", payload, reply)
		}
	}
}

func TestAgentDeliveryUsesFirstStringSenderLabel(t *testing.T) {
	for _, tc := range []struct{ name, sender, label, promptLabel string }{
		{"null falls through", `{"sessionName":null,"sessionId":"durable","activeSessionId":"active"}`, "durable", "durable"},
		{"empty stops fallback", `{"sessionName":"","sessionId":"durable"}`, "", "unknown"},
		{"name wins", `{"sessionName":"named","sessionId":"durable"}`, "named", "named"},
		{"no string", `{"sessionName":null,"sessionId":12}`, "unknown", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := json.RawMessage(`{"message":"hello","sender":` + tc.sender + `}`)
			input, err := ParseAgentDeliveryInput(payload, false)
			if err != nil || input.SenderName != tc.label {
				t.Errorf("sender label = %q, %v; want %q", input.SenderName, err, tc.label)
			}
			worker := NewWorker(WorkerConfig{ActiveSessionID: "target"}, nil)
			setCreatedForTest(worker)
			if reply := worker.HandleWorkerDeliverMessage(payload); !reply.Success {
				t.Fatalf("delivery rejected: %+v", reply)
			}
			if got := worker.Core.steeringItems()[0].Message; got != "[agent-message from "+tc.promptLabel+"]\n\nhello" {
				t.Errorf("queued prompt = %q", got)
			}
		})
	}
}

func TestDirectAgentDeliveryCountsOrdinaryPromptsTowardCapacity(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	for range 10 {
		worker.Core.setQueue(LaneSteering, append(worker.Core.steeringItems(), QueuedItem{Message: "prompt"}))
		worker.Core.setQueue(LaneFollowUp, append(worker.Core.followUpItems(), QueuedItem{Message: "follow-up"}))
	}
	response := worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":"hello"}`))
	if response.Success || response.Error == nil || *response.Error != "Target session has too many pending messages: 20 unfinished, limit is 20" {
		t.Fatalf("delivery at capacity: %+v", response)
	}
	if len(worker.Core.steeringItems()) != 10 || len(worker.Core.followUpItems()) != 10 {
		t.Fatal("rejected delivery modified the queue")
	}
}

func TestChildReplyGoalRetryObservesQueuedDelivery(t *testing.T) {
	dir := t.TempDir()
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.Register(ChildRecord{ChildID: "child", ActiveSessionID: "child"})
	engine := &AgentSessionEngine{config: AgentEngineConfig{CWD: dir, AgentDir: dir}, goalContinuation: &GoalContinuationGate{}, children: children}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "parent", AgentDir: dir}, engine)
	setCreatedForTest(worker)
	var probes []bool
	engine.SetWorkerCallbacks(EngineCallbacks{
		GoalAdmissionProbe: func() bool {
			queued := len(worker.Snapshot().steeringItems()) != 0
			probes = append(probes, queued)
			return queued
		},
		GoalAdmission: func(any) error { return nil },
	})
	reply := worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":"hello","sender":{"activeSessionId":"child"}}`))
	if !reply.Success || len(probes) == 0 {
		t.Fatalf("reply = %+v, goal probes = %v", reply, probes)
	}
	for _, queued := range probes {
		if !queued {
			t.Fatalf("goal retried before the child delivery entered the queue: %v", probes)
		}
	}
}

func TestReseededChildReplyMatchesDurableSenderID(t *testing.T) {
	dir := t.TempDir()
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.Register(ChildRecord{ChildID: "child", ActiveSessionID: "durable", State: ReseededRunState(RunVerdict{Kind: "done"}), rlmChildRecordExtra: rlmChildRecordExtra{promptAdmitted: true}})
	engine := &AgentSessionEngine{config: AgentEngineConfig{CWD: dir, AgentDir: dir}, children: children}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "parent", AgentDir: dir}, engine)
	setCreatedForTest(worker)
	response := worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":"report","sender":{"activeSessionId":"new-active","sessionId":"durable"}}`))
	if !response.Success || children.AnyAwaitingReply() {
		t.Fatalf("response=%+v awaiting=%v", response, children.AnyAwaitingReply())
	}
}

func TestChildReplyMarkerPrecedesInboxRefusal(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"agentInbox":{"enabled":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.Register(ChildRecord{
		ChildID: "child", ActiveSessionID: "active", State: ReseededRunState(RunVerdict{Kind: "done"}),
		rlmChildRecordExtra: rlmChildRecordExtra{promptAdmitted: true},
	})
	engine := &AgentSessionEngine{config: AgentEngineConfig{CWD: dir, AgentDir: dir}, children: children, goalContinuation: &GoalContinuationGate{}}
	var probes int
	engine.SetWorkerCallbacks(EngineCallbacks{
		GoalAdmissionProbe: func() bool { probes++; return false },
		GoalAdmission:      func(any) error { return nil },
	})
	worker := NewWorker(WorkerConfig{ActiveSessionID: "parent", AgentDir: dir}, engine)
	setCreatedForTest(worker)
	worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":" ","sender":{"activeSessionId":"active"}}`))
	if !children.AnyAwaitingReply() {
		t.Fatal("invalid message marked as a reply")
	}
	other := worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":"hello","priority":"low","inboxOnly":true,"sender":{"activeSessionId":"other"}}`))
	if other.Success || probes != 0 || !children.AnyAwaitingReply() {
		t.Fatalf("untracked sender: reply = %+v, goal probes = %d, awaiting reply = %v", other, probes, children.AnyAwaitingReply())
	}
	reply := worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":"hello","priority":"low","inboxOnly":true,"sender":{"activeSessionId":"active"}}`))
	if reply.Success || reply.Error == nil || *reply.Error != "Target session inbox is disabled" {
		t.Fatalf("delivery response = %+v", reply)
	}
	if children.AnyAwaitingReply() || probes != 1 {
		t.Fatalf("tracked reply: awaiting reply = %v, goal probes = %d", children.AnyAwaitingReply(), probes)
	}
}

func TestWorkerDeliveryValidatesWithoutTrimmingMessage(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	if reply := worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":" \n\t "}`)); reply.Success {
		t.Fatal("accepted whitespace-only delivery")
	}
	const message = " \thello\n "
	reply := worker.HandleWorkerDeliverMessage(json.RawMessage(`{"message":" \thello\n "}`))
	if !reply.Success {
		t.Fatalf("delivery rejected: %+v", reply)
	}
	var receipt struct{ Message string }
	if err := json.Unmarshal(reply.Data.(json.RawMessage), &receipt); err != nil || receipt.Message != message {
		t.Fatalf("receipt message = %q (%v), want %q", receipt.Message, err, message)
	}
	row := worker.Core.steeringItems()[0]
	if row.Message != "[agent-message from unknown]\n\n"+message || row.AgentMessage == nil || *row.AgentMessage != message {
		t.Fatalf("queued message = %q (%+v)", row.Message, row)
	}
}

func TestWorkerDeliverMessageAdmitsDirectAgentRow(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	payload := json.RawMessage(`{"message":"hello from child","sender":{"sessionName":"child","activeSessionId":"child-1","parentActiveSessionId":"s1"},"deliveryMode":"follow_up"}`)
	response := worker.HandleWorkerDeliverMessage(payload)
	if !response.Success {
		t.Fatalf("delivery rejected: %#v", response)
	}
	if len(worker.Core.followUpItems()) != 1 || worker.Core.followUpItems()[0].AgentMessage == nil || *worker.Core.followUpItems()[0].AgentMessage != "hello from child" {
		t.Fatalf("direct delivery row missing: %#v", worker.Core.followUpItems())
	}
	if worker.Core.followUpItems()[0].Message != "[agent-message from child:child]\n\nhello from child" || len(worker.Core.followUpItems()[0].CustomMessage) == 0 {
		t.Fatalf("direct message rendering lost: %#v", worker.Core.followUpItems()[0])
	}
}

func TestWorkerHandlePromptAdmitsAndRespectsSuspendedInput(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	response := worker.HandlePrompt(json.RawMessage(`{"message":"hello"}`), false)
	if !response.Success {
		t.Fatalf("prompt rejected: %+v", response)
	}
	snapshot := worker.Snapshot()
	if len(snapshot.steeringItems()) != 1 || snapshot.steeringItems()[0].Message != "hello" || snapshot.steeringItems()[0].Policy != TurnDirect {
		t.Fatalf("unexpected queue: %+v", snapshot.steeringItems())
	}
	worker.Core.setQueue(LaneSteering, nil)
	worker.Core.QueuedInputSuspended = true
	response = worker.HandlePrompt(json.RawMessage(`{"message":"next"}`), false)
	if response.Success || response.Error == nil || *response.Error != QueuedInputSuspended {
		t.Fatalf("suspended prompt response: %+v", response)
	}
	response = worker.HandlePrompt(json.RawMessage(`{"message":"next","streamingBehavior":"steer"}`), false)
	if !response.Success || worker.Core.QueuedInputSuspended {
		t.Fatalf("resume prompt response: %+v", response)
	}
}

func TestWorkerPromptDisablesTemplateExpansionAfterQueueRecovery(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	if response := worker.HandlePrompt(json.RawMessage(`{"message":"/literal","expandPromptTemplates":false}`), false); !response.Success {
		t.Fatalf("queue response: %+v", response)
	}
	pending := worker.Snapshot().steeringItems()
	if len(pending) != 1 {
		t.Fatalf("queued prompts: %+v", pending)
	}
	restored := queueItemFromRecord(queueLaneRecords(pending)[0])
	request := promptRequest(restored, nil, LaneSteering)
	if !request.SkipPromptTemplates {
		t.Fatal("template expansion opt-out was lost between admission and execution")
	}
}

func TestWorkerHandleQueueAdmitsVisibleItemsAndResumes(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	worker.Core.QueuedInputSuspended = true
	response := worker.HandleQueue(json.RawMessage(`{"message":"later"}`), LaneFollowUp)
	if !response.Success || worker.Core.QueuedInputSuspended {
		t.Fatalf("queue response: %+v", response)
	}
	snapshot := worker.Snapshot()
	if len(snapshot.followUpItems()) != 1 || !snapshot.followUpItems()[0].QueueVisible || snapshot.followUpItems()[0].Policy != TurnQueued {
		t.Fatalf("unexpected queue: %+v", snapshot.followUpItems())
	}
}

func TestWorkerQueueRequiresSingleUseCapabilityForChildStatus(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	payload := map[string]any{
		"message":       "child finished",
		"customMessage": json.RawMessage(`{"role":"custom","customType":"rlm_child_terminal_notice","content":"child finished"}`),
	}
	if got := worker.HandleQueue(json.RawMessage(`{"message":"child finished","customMessage":{"role":"custom","customType":"rlm_child_terminal_notice"}}`), LaneFollowUp); got.Success {
		t.Fatal("accepted a client-supplied child status notice")
	}
	payload["rlmNoticeNonce"] = MintChildStatusNoticeCapability()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if got := worker.HandleQueue(raw, LaneFollowUp); !got.Success {
		t.Fatalf("rejected a minted child status notice: %+v", got)
	}
	if got := worker.HandleQueue(raw, LaneFollowUp); got.Success || len(worker.Snapshot().followUpItems()) != 1 {
		t.Fatalf("replayed child status notice: %+v", got)
	}
}

func TestWorkerAbortParksQueueVisibleInputsThenResumesThem(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	worker.HandleQueue(json.RawMessage(`{"message":"keep"}`), LaneSteering)
	worker.HandleAbort()
	if !worker.Core.QueuedInputSuspended || len(worker.Core.steeringItems()) != 1 {
		t.Fatalf("abort did not park visible queue: %+v", worker.Core)
	}
	worker.HandleAbortAndSendQueued()
	if worker.Core.QueuedInputSuspended || !worker.Core.ForcedAllSteering || !worker.Core.steeringItems()[0].ForcedBatch {
		t.Fatalf("abort-and-send did not resume preserved inputs: %+v", worker.Core)
	}
}

func TestWorkerDispatchRoutesQueueCommands(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	if got := worker.DispatchCommand(context.Background(), "steer", json.RawMessage(`{"message":"one"}`)); !got.Success {
		t.Fatalf("steer: %+v", got)
	}
	if got := worker.DispatchCommand(context.Background(), "follow_up", json.RawMessage(`{"message":"two"}`)); !got.Success {
		t.Fatalf("follow-up: %+v", got)
	}
	cleared := worker.DispatchCommand(context.Background(), "clear_queue", nil)
	if !cleared.Success {
		t.Fatalf("clear: %+v", cleared)
	}
	data, ok := cleared.Data.(map[string]any)
	if !ok {
		t.Fatalf("clear data: %#v", cleared.Data)
	}
	if len(data["steering"].([]string)) != 1 || len(data["followUp"].([]string)) != 1 {
		t.Fatalf("cleared lanes: %#v", data)
	}
	if response := worker.DispatchCommand(context.Background(), "unknown", nil); response.Success || response.Error == nil {
		t.Fatalf("unknown command accepted: %+v", response)
	}
}

func TestWorkerGetQueueAndResumeQueue(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.QueuedInputSuspended = true
		preview := "shown"
		core.setQueue(LaneSteering, []QueuedItem{{Message: "raw", Preview: &preview}})
	})
	response := worker.DispatchCommand(context.Background(), "get_queue", nil)
	if !response.Success {
		t.Fatalf("get queue: %+v", response)
	}
	data := response.Data.(map[string]any)
	if data["steering"].([]string)[0] != "shown" {
		t.Fatalf("queue preview: %#v", data)
	}
	response = worker.DispatchCommand(context.Background(), "resume_queue", nil)
	if !response.Success || worker.Core.QueuedInputSuspended {
		t.Fatalf("resume queue: %+v", response)
	}
}

func TestWorkerSetQueueModeUpdatesAndPersists(t *testing.T) {
	agentDir := t.TempDir()
	cwd := t.TempDir()
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1", AgentDir: agentDir}, nil)
	setCreatedForTest(worker)
	worker.Core.CWD = cwd
	response := worker.DispatchCommand(context.Background(), "set_steering_mode", json.RawMessage(`{"mode":"one-at-a-time"}`))
	if !response.Success {
		t.Fatalf("set mode: %+v", response)
	}
	if worker.Core.SteeringMode != "one-at-a-time" {
		t.Fatalf("live mode: %s", worker.Core.SteeringMode)
	}
	raw, err := os.ReadFile(filepath.Join(agentDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err = json.Unmarshal(raw, &settings); err != nil {
		t.Fatal(err)
	}
	if settings["steeringMode"] != "one-at-a-time" {
		t.Fatalf("saved settings: %#v", settings)
	}
	response = worker.DispatchCommand(context.Background(), "set_follow_up_mode", json.RawMessage(`{"mode":"invalid"}`))
	if response.Success || worker.Core.FollowUpMode != "one-at-a-time" {
		t.Fatalf("invalid mode mutated state: %+v", response)
	}
}

func TestWorkerShutdownStopsAdmissionAndPreservesQueuedInputs(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	if response := worker.DispatchCommand(context.Background(), "steer", json.RawMessage(`{"message":"queued"}`)); !response.Success {
		t.Fatalf("queue: %+v", response)
	}
	response := worker.DispatchCommand(context.Background(), "shutdown", json.RawMessage(`{"daemonShutdown":true}`))
	if !response.Success {
		t.Fatalf("shutdown: %+v", response)
	}
	if !worker.Core.ShutdownRequested || worker.Core.QueuedInputSuspended || len(worker.Core.steeringItems()) != 1 {
		t.Fatalf("shutdown state: %+v", worker.Core)
	}
}

func TestShutdownRecoveryFailureCanRetryWithoutLosingQueue(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal-dir")
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "recovery.jsonl")
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: dir, RecoveryJournalPath: path}, nil)
	setCreatedForTest(w)
	w.Core.Busy = true
	w.Core.setQueue(LaneSteering, []QueuedItem{{Message: "pending steering", QueueVisible: true}})
	w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "pending follow-up", QueueVisible: true}})
	w.turnCancel = func() {
		w.mutateCoreForTest(t, func(core *SessionCore) {
			core.Busy = false
			close(w.stateChanged)
			w.stateChanged = make(chan struct{})
		})
	}
	request := json.RawMessage(`{"daemonShutdown":true}`)
	if response := w.HandleShutdown(context.Background(), request); response.Success {
		t.Fatal("shutdown succeeded despite recovery persistence failure")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if response := w.HandleShutdown(context.Background(), request); !response.Success {
		t.Fatalf("shutdown retry: %+v", response)
	}
	journal, err := OpenWorkerRecoveryJournal(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if record := journal.latest["active"]; !record.Busy || record.QueueSuspended == nil || *record.QueueSuspended {
		t.Fatalf("restart lifecycle state: %+v", record)
	}
}

func TestWorkerRenamePersistsAndEmitsSessionNameChanges(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	path := "s1"
	seedProjectionTranscript(t, dir, path, `{"type":"session","id":"s1","timestamp":"2024-01-01T00:00:00Z","cwd":"/tmp"}`)
	store, err := OpenSessionFileWindowed(path)
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(worker)
	worker.Core.Store = store
	events, _, unsubscribe := worker.Events.SubscribeFrom()
	defer unsubscribe()
	response := worker.DispatchCommand(context.Background(), "rename", json.RawMessage(`{"name":"first"}`))
	if !response.Success {
		t.Fatalf("rename: %+v", response)
	}
	response = worker.DispatchCommand(context.Background(), "set_session_name", json.RawMessage(`{"name":"second","renamedBy":"parent"}`))
	if !response.Success {
		t.Fatalf("rename: %+v", response)
	}
	if len(store.Entries) != 3 || store.Entries[1].Type != "session_info" || store.Entries[2].Type != "custom_message" {
		t.Fatalf("rename entries: %+v", store.Entries)
	}
	for range 2 {
		if frame := <-events; frame.OutboundType != "session_event" {
			t.Fatalf("event frame: %+v", frame)
		}
	}
}

func TestWorkerGetLastAssistantTextSkipsNewerEmptyRows(t *testing.T) {
	store := &SessionFile{byID: map[string]int{}}
	for _, message := range []string{`{"role":"assistant","content":[{"type":"text","text":"first"},{"type":"text","text":"answer"}]}`, `{"role":"user","content":"question"}`, `{"role":"assistant","content":[]}`} {
		if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(message)}, "2024-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = store
	})
	response := worker.DispatchCommand(context.Background(), "get_last_assistant_text", nil)
	if !response.Success || response.Data.(map[string]any)["text"] != "first answer" {
		t.Fatalf("assistant text: %+v", response)
	}
}

func TestWorkerGetSessionHeaderAndStats(t *testing.T) {
	store := &SessionFile{Header: SessionHeader{ID: "s1", Timestamp: "2024-01-01T00:00:00Z", CWD: "/tmp"}, byID: map[string]int{}}
	if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"hello"}`)}, "2024-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = store
	})
	header := worker.DispatchCommand(context.Background(), "get_session_header", nil)
	if !header.Success {
		t.Fatalf("session header: %+v", header)
	}
	data := header.Data.(map[string]any)
	var parsed SessionHeader
	if err := json.Unmarshal(data["header"].(json.RawMessage), &parsed); err != nil || parsed.ID != "s1" {
		t.Fatalf("header: %+v, %v", parsed, err)
	}
	stats := worker.DispatchCommand(context.Background(), "get_session_stats", nil)
	if !stats.Success {
		t.Fatalf("session stats: %+v", stats)
	}
}

func TestWorkerSessionStatsWireOrderAndCost(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	path := "stats-id"
	data := `{"type":"session","id":"stats-id","timestamp":"t","cwd":"/tmp"}
{"type":"message","id":"u","timestamp":"t","message":{"role":"user","content":"12345678"}}
{"type":"message","id":"a","parentId":"u","timestamp":"t","message":{"role":"assistant","content":[{"type":"toolCall","name":"x","arguments":{}}],"usage":{"input":20,"output":3,"cacheRead":5,"cacheWrite":2,"totalTokens":30,"cost":{"total":1.0}}}}
{"type":"message","id":"tr","parentId":"a","timestamp":"t","message":{"role":"toolResult","content":"ok"}}
`
	seedProjectionTranscript(t, dir, path, data)
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = store
	})
	response := worker.DispatchCommand(context.Background(), "get_session_stats", nil)
	if !response.Success {
		t.Fatalf("stats: %+v", response)
	}
	raw, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	encodedPath, err := json.Marshal(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"sessionFile":` + string(encodedPath) + `,"sessionId":"stats-id","userMessages":1,"assistantMessages":1,"toolCalls":1,"toolResults":1,"totalMessages":3,"tokens":{"input":20,"output":3,"cacheRead":5,"cacheWrite":2,"total":30},"cost":1.0}`
	if string(raw) != want {
		t.Fatalf("stats wire = %s, want %s", raw, want)
	}
}

func TestWorkerGetMessagesSupportsTranscriptPages(t *testing.T) {
	store := &SessionFile{byID: map[string]int{}}
	for _, message := range []string{`{"role":"user","content":"one"}`, `{"role":"assistant","content":"two"}`} {
		if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(message)}, "2024-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = store
	})
	response := worker.DispatchCommand(context.Background(), "get_messages", json.RawMessage(`{"page":{"from":"start","limit":1}}`))
	if !response.Success {
		t.Fatalf("messages: %+v", response)
	}
	data := response.Data.(map[string]any)
	if len(data["messages"].([]json.RawMessage)) != 1 || !data["more"].(bool) {
		t.Fatalf("page: %#v", data)
	}
}

func TestWorkerGetMessagesPagesAcrossHistoryWindow(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store.Path = store.Header.ID
	const stamp = "2026-01-01T00:00:00.000Z"
	older := store.AppendMessage(json.RawMessage(`{"role":"user","content":"older"}`), stamp)
	latest := store.AppendMessage(json.RawMessage(`{"role":"user","content":"latest"}`), stamp)
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	store.Entries, store.byID = store.Entries[1:], map[string]int{latest: 0}
	store.SetWindowView(SessionWindowView{LoadedEntries: 1, RetainedIDs: map[string]bool{latest: true}})
	t.Cleanup(store.ClearWindowView)
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = store
	setCreatedForTest(worker)
	payload, err := json.Marshal(map[string]any{
		"page":          map[string]any{"from": "end", "before": latest, "limit": 1},
		"historyLeafId": older,
	})
	if err != nil {
		t.Fatal(err)
	}
	response := worker.HandleGetMessages(payload)
	if !response.Success {
		t.Fatal(responseError(response))
	}
	data := response.Data.(map[string]any)
	if first, _ := data["firstEntryId"].(*string); first == nil || *first != older || data["more"] != false || len(store.Entries) != 1 {
		t.Fatalf("page or resident window is incorrect: %#v", data)
	}
}

func TestWorkerGetMessagesHydrationPreservesClearedLeaf(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	path := "history"
	data := `{"type":"session","id":"history","timestamp":"t","cwd":"/"}` + "\n" +
		`{"type":"message","id":"","timestamp":"t","message":{"role":"user","content":"hidden"}}` + "\n"
	seedProjectionTranscript(t, dir, path, data)
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store.SetWindowView(SessionWindowView{LoadedEntries: len(store.Entries), RetainedIDs: map[string]bool{"": true}})
	t.Cleanup(store.ClearWindowView)
	if err := store.BranchTo(nil); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = store
	setCreatedForTest(worker)
	response := worker.HandleGetMessages(json.RawMessage(`{"page":{"from":"start","limit":10}}`))
	if !response.Success {
		t.Fatal(responseError(response))
	}
	if messages := response.Data.(map[string]any)["messages"].([]json.RawMessage); len(messages) != 0 {
		t.Fatalf("cleared branch exposed messages: %s", messages)
	}
}

func TestWorkerGetMessagesElidesImagesOnRequest(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.AppendMessage(json.RawMessage(`{"role":"toolResult","content":[{"type":"image","data":"abc","mimeType":"image/png"}]}`), "2026-01-01T00:00:00.000Z")
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = store
	setCreatedForTest(worker)
	response := worker.HandleGetMessages(json.RawMessage(`{"capabilities":["elide_snapshot_images"]}`))
	if !response.Success {
		t.Fatal(responseError(response))
	}
	rows := response.Data.(map[string]any)["messages"].([]json.RawMessage)
	if len(rows) != 1 || string(rows[0]) != `{"content":[{"data":"","elidedBytes":3,"mimeType":"image/png","type":"image"}],"role":"toolResult"}` {
		t.Fatalf("image not elided: %s", rows)
	}
}

func TestWorkerTranscriptReadsDuringAppends(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	store := NewSessionFile(t.TempDir(), nil, 0)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = store
	})
	message := json.RawMessage(`{"role":"user","content":"entry"}`)
	start, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		<-start
		for range 100 {
			worker.mutateCoreForTest(t, func(core *SessionCore) {
				store.AppendMessage(message, "")
			})
			runtime.Gosched()
		}
	}()
	defer func() { <-done }()
	close(start)
	for range 100 {
		for _, read := range []func() DaemonResponse{
			func() DaemonResponse {
				return worker.HandleGetSessionMessages(json.RawMessage(`{"start":-1,"limit":1}`))
			},
			worker.HandleGetLastAssistantText,
			worker.HandleGetSessionStats,
		} {
			if reply := read(); !reply.Success {
				t.Fatalf("query during append failed: %+v", reply)
			}
		}
	}
}

func TestWorkerGetSessionMessagesAppliesRoleFilter(t *testing.T) {
	store := &SessionFile{byID: map[string]int{}}
	for _, message := range []string{`{"role":"user","content":"question"}`, `{"role":"assistant","content":"answer"}`} {
		if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(message)}, "2024-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = store
	})
	response := worker.DispatchCommand(context.Background(), "get_session_messages", json.RawMessage(`{"start":0,"limit":10,"roles":["user"]}`))
	if !response.Success {
		t.Fatalf("session messages: %+v", response)
	}
	var messages struct {
		Messages []SessionMessageRow `json:"messages"`
		Total    int                 `json:"total"`
	}
	if err := json.Unmarshal(response.Data.(json.RawMessage), &messages); err != nil {
		t.Fatal(err)
	}
	if messages.Total != 1 || len(messages.Messages) != 1 || messageRoleValue(messages.Messages[0].Message) != "user" {
		t.Fatalf("filtered messages: %+v", messages)
	}
}

func TestWorkerGetStateProjectsRustSessionSummary(t *testing.T) {
	store := &SessionFile{Header: SessionHeader{ID: "s1", Timestamp: "2024-01-01T00:00:00Z"}, byID: map[string]int{}}
	if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"hello"}`)}, "2024-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{modelSelection: NewModelSelectionState(EngineModelSelection{})}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", WorkerInstanceID: "worker-instance"}, engine)
	worker.rosterDeltaSequence.Store(4)
	setCreatedForTest(worker)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = store
		core.setQueue(LaneSteering, []QueuedItem{{Message: "next"}})
	})
	response := worker.DispatchCommand(context.Background(), "get_state", nil)
	if !response.Success {
		t.Fatalf("get state: %+v", response)
	}
	encoded, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"id": `"active"`, "activeSessionId": `"active"`, "sessionId": `"s1"`,
		"lifecycle": `"live"`, "messageCount": "1", "firstMessage": `"hello"`,
		"hasRegisteredCronJob": "false", "thinkingLevel": `"off"`,
		"isQuotaParked": "false", "isBashRunning": "false", "rosterDeltaSequence": "4",
		"workerInstanceId": `"worker-instance"`, "anthropicWarningShown": "false", "daybreakBlue": "false",
	} {
		if got := string(data[key]); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
	for _, key := range []string{"lastActivityAt", "rlmDepth", "sessionActions", "contextHealth", "workerState", "workerPid"} {
		if _, ok := data[key]; !ok {
			t.Errorf("summary is missing %s: %s", key, encoded)
		}
	}
	var health map[string]json.RawMessage
	if err := json.Unmarshal(data["contextHealth"], &health); err != nil {
		t.Fatal(err)
	}
	if _, ok := health["activeMsSinceCompaction"]; !ok {
		t.Errorf("context health is missing activeMsSinceCompaction: %s", data["contextHealth"])
	}
	for _, key := range []string{"sessionName", "toolUseCount"} {
		if _, ok := data[key]; ok {
			t.Errorf("summary includes absent optional %s: %s", key, encoded)
		}
	}

	empty := NewWorker(WorkerConfig{ActiveSessionID: "empty"}, nil)
	setCreatedForTest(empty)
	empty.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = NewSessionFile("", nil, 0)
	})
	response = empty.DispatchCommand(context.Background(), "get_state", nil)
	if !response.Success {
		t.Fatalf("empty get state: %+v", response)
	}
	encoded, err = json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	data = nil
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	if _, ok := data["firstMessage"]; ok {
		t.Errorf("summary includes absent firstMessage: %s", encoded)
	}
}
func TestWorkerSetAutoCompactionUpdatesState(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	response := worker.DispatchCommand(context.Background(), "set_auto_compaction", json.RawMessage(`{"enabled":false}`))
	if !response.Success || worker.Core.AutoCompactionEnabled {
		t.Fatalf("disable auto compaction: %+v", response)
	}
	response = worker.DispatchCommand(context.Background(), "set_auto_compaction", json.RawMessage(`{"enabled":true}`))
	if !response.Success || !worker.Core.AutoCompactionEnabled {
		t.Fatalf("enable auto compaction: %+v", response)
	}
}

func TestWorkerAbortRetryMarksPendingCancellation(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	response := worker.DispatchCommand(context.Background(), "abort_retry", nil)
	if !response.Success || !worker.Core.RetryAbortRequested {
		t.Fatalf("abort retry: %+v", response)
	}
}

func TestWorkerWaitForHeadlessCompletionReturnsDisabledStatus(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	response := worker.DispatchCommand(context.Background(), "wait_for_headless_completion", json.RawMessage(`{}`))
	if !response.Success {
		t.Fatalf("headless completion: %+v", response)
	}
	data := response.Data.(map[string]any)
	if data["enabled"] != false || data["outstandingBackgroundJobs"] != uint64(0) {
		t.Fatalf("status: %#v", data)
	}
}

func TestWorkerMarkAnthropicWarningShownPersistsOnce(t *testing.T) {
	store := &SessionFile{byID: map[string]int{}}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	worker.Core.Store = store
	for range 2 {
		response := worker.DispatchCommand(context.Background(), "mark_anthropic_warning_shown", nil)
		if !response.Success {
			t.Fatalf("mark warning: %+v", response)
		}
	}
	if !store.AnthropicWarningShown() || len(store.Entries) != 1 {
		t.Fatalf("warning marker state: shown=%t entries=%d", store.AnthropicWarningShown(), len(store.Entries))
	}
}

func TestWorkerGetSessionContextReturnsActiveBranchContext(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s1"}, nil)
	setCreatedForTest(worker)
	worker.Core.Store = &SessionFile{byID: map[string]int{}}
	response := worker.DispatchCommand(context.Background(), "get_session_context", nil)
	if !response.Success {
		t.Fatalf("get session context: %+v", response)
	}
	data := response.Data.(map[string]any)["context"].(map[string]any)
	if data["thinkingLevel"] != "off" || reflect.ValueOf(data["messages"]).Len() != 0 || data["model"] != nil {
		t.Fatalf("context: %#v", data)
	}
}

func TestAgentDeliveryRejectsInvalidDeliveryMode(t *testing.T) {
	for _, payload := range []string{`{"message":"hello","deliveryMode":"invalid"}`, `{"message":"hello","deliveryMode":null}`, `{"message":"hello","deliveryMode":false}`} {
		if _, err := ParseAgentDeliveryInput(json.RawMessage(payload), false); err == nil {
			t.Errorf("invalid delivery mode accepted: %s", payload)
		}
	}
}
