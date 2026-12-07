package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestReattachSubscribesToEventsAfterReplay(t *testing.T) {
	worker := NewResidentWorker("active", WorkerDescriptor{WorkerID: "active", RootActiveSessionID: "active"}, "")
	worker.route.Connected = true
	worker.route.SessionReady = true
	worker.commandChannel = newWorkerRequestQueue(1)
	registry := NewSessionRegistry()
	registry.Insert(worker)
	subscribers := NewSessionSubscribers()
	attached := NewClientSubscriptions("client", 4)
	s := &Supervisor{registry: registry, sessionBindings: newSessionBindingTable(), subscribers: subscribers}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	payload := json.RawMessage(`{"type":"reattach","activeSessionId":"active","targetActiveSessionId":"active","resumeCursor":{"generation":"g","sequence":2}}`)
	req := clientCommandContext{ctx: ctx, clientID: "client", envelope: ParsedDaemonCommand{ID: "req", Type: "reattach", Command: payload}, command: DaemonCommand{Type: "reattach"}, connection: &clientConnection{attached: attached, pause: NewClientConnectionState()}}
	done := make(chan ClientDispatchResult, 1)
	go func() {
		result, _ := s.executeAttachClientCommand(req)
		done <- result
	}()
	routed, err := worker.commandChannel.receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var forwarded map[string]json.RawMessage
	if err := json.Unmarshal(routed.Payload, &forwarded); err != nil {
		t.Fatal(err)
	}
	if string(forwarded["resumeCursor"]) != `{"generation":"g","sequence":2}` {
		t.Fatalf("cursor not forwarded: %s", routed.Payload)
	}
	success, active := true, "active"
	reply := []byte(`{"type":"response","command":"reattach","success":true,"data":{"activeSessionId":"active","replay":{"status":"replayed"}}}`)
	if !worker.ResolvePending(routed.RequestID, WorkerReply{Relayed: &WorkerRelay{Success: &success, ActiveSessionID: &active, Payload: reply}}) {
		t.Fatal("missing pending request")
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	event := json.RawMessage(`{"type":"event"}`)
	if outcome := subscribers.Publish("active", event); outcome.Delivered != 1 {
		t.Fatalf("live event after replay delivered to %d clients", outcome.Delivered)
	}
}

func TestReboundStatsPreservesWorkerDataOrder(t *testing.T) {
	id, file := "durable", "/synthetic/session.jsonl"
	worker := NewResidentWorker("current", WorkerDescriptor{RootActiveSessionID: "current", RootSessionID: &id, SessionFile: file}, "")
	worker.route.Connected = true
	worker.route.SessionReady = true
	worker.commandChannel = newWorkerRequestQueue(1)
	s := &Supervisor{registry: NewSessionRegistry(), sessionBindings: newSessionBindingTable(), subscribers: NewSessionSubscribers()}
	s.RecordSessionBinding("old", &id, &file)
	s.RecordSessionBinding("current", &id, &file)
	s.registry.Insert(worker)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	connection := &clientConnection{id: "client", clientID: "client", attached: NewClientSubscriptions("client", 4), pause: NewClientConnectionState()}
	done := make(chan ClientDispatchResult, 1)
	go func() {
		done <- s.DispatchClientCommand(ctx, connection, `{"type":"command","id":"req","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"get_session_stats","activeSessionId":"old"}}`)
	}()
	routed, err := worker.commandChannel.receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const data = `{"sessionId":"durable","tokens":{"input":9007199254740993,"output":2,"total":9007199254740995},"cost":0.0}`
	success := true
	if !worker.ResolvePending(routed.RequestID, WorkerReply{Relayed: &WorkerRelay{Success: &success, Payload: []byte(`{"type":"response","command":"get_session_stats","success":true,"data":` + data + `}`)}}) {
		t.Fatal("missing pending request")
	}
	select {
	case result := <-done:
		if len(result.Frames) != 1 {
			t.Fatalf("frames = %q", result.Frames)
		}
		var response struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(result.Frames[0], &response); err != nil {
			t.Fatal(err)
		}
		if string(response.Data) != data {
			t.Fatalf("data = %s, want %s", response.Data, data)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestDetachStopsDeliveringSubscribedEvents(t *testing.T) {
	worker := NewResidentWorker("active", WorkerDescriptor{WorkerID: "active", RootActiveSessionID: "active"}, "")
	worker.route.Connected = true
	worker.route.SessionReady = true
	worker.commandChannel = newWorkerRequestQueue(1)
	registry := NewSessionRegistry()
	registry.Insert(worker)
	subscribers := NewSessionSubscribers()
	attached := NewClientSubscriptions("client", 4)
	attached.Attach(subscribers, "active")
	s := &Supervisor{registry: registry, sessionBindings: newSessionBindingTable(), subscribers: subscribers, inputPauses: &SupervisorPauseTable{}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	connection := &clientConnection{id: "client", clientID: "client", attached: attached, pause: NewClientConnectionState()}
	done := make(chan ClientDispatchResult, 1)
	go func() {
		done <- s.DispatchClientCommand(ctx, connection, `{"type":"command","id":"req","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"detach","activeSessionId":"active"}}`)
	}()
	routed, err := worker.commandChannel.receive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	success := true
	reply := []byte(`{"type":"response","command":"detach","success":true}`)
	if !worker.ResolvePending(routed.RequestID, WorkerReply{Relayed: &WorkerRelay{Success: &success, Payload: reply}}) {
		t.Fatal("missing pending request")
	}
	select {
	case result := <-done:
		if !responseSuccessFrame(result.Frames[0]) {
			t.Fatalf("response: %s", result.Frames[0])
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if outcome := subscribers.Publish("active", json.RawMessage(`{"type":"event"}`)); outcome.Delivered != 0 {
		t.Fatalf("event delivered to %d detached clients", outcome.Delivered)
	}
}
