package daemon

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/telemetry"
)

func TestRootIdentityBindingNotifiesSupersededSubscriber(t *testing.T) {
	id, file := "durable", "/session.jsonl"
	s := &Supervisor{sessionBindings: newSessionBindingTable(), subscribers: NewSessionSubscribers()}
	s.RecordSessionBinding("old", &id, &file)
	attached := NewClientSubscriptions("client", 1)
	attached.Attach(s.subscribers, "old")
	state := supervisorResidentIdentityState{supervisor: s, resident: NewResidentWorker("current", WorkerDescriptor{}, "")}
	state.RecordIdentityBinding(id, file)
	select {
	case raw := <-attached.Queue:
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"type": "session_binding", "previousActiveSessionId": "old", "activeSessionId": "current", "sessionId": id, "sessionFile": file}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("binding = %#v, want %#v", got, want)
		}
	default:
		t.Fatal("superseded subscriber did not receive binding")
	}
}

func TestRebindConnectionPublishesDurableSessionIdentity(t *testing.T) {
	sessionID := "durable-session"
	resident := NewResidentWorker("current-active", WorkerDescriptor{
		RootActiveSessionID: "current-active", RootSessionID: &sessionID, SessionFile: "/session.jsonl",
	}, "")
	subscribers := NewSessionSubscribers()
	attached := NewClientSubscriptions("client", 1)
	attached.Attach(subscribers, "old-active")
	supervisor := &Supervisor{subscribers: subscribers}
	if got := supervisor.RebindConnection("old-active", resident, attached); got != "current-active" {
		t.Fatalf("rebound to %q", got)
	}
	select {
	case raw := <-attached.Queue:
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"type": "session_binding", "previousActiveSessionId": "old-active", "activeSessionId": "current-active", "sessionId": "durable-session", "sessionFile": "/session.jsonl"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("binding = %#v, want %#v", got, want)
		}
	default:
		t.Fatal("missing session binding")
	}
}

func TestBindingTargetDoesNotRouteBackToSupersededResident(t *testing.T) {
	id, file := "session", "/missing/session.jsonl"
	s := &Supervisor{sessionBindings: newSessionBindingTable(), subscribers: NewSessionSubscribers(), registry: NewSessionRegistry()}
	s.RecordSessionBinding("old", &id, &file)
	s.RecordSessionBinding("replacement", &id, &file)
	old := NewResidentWorker("old", WorkerDescriptor{SessionFile: file, RootSessionID: &id}, "")
	old.route = WorkerRouteState{Connected: true, SessionReady: true}
	s.registry.Insert(old)
	if got := s.BindingTarget("old"); got != nil {
		t.Fatalf("stale selector routed back to superseded resident %q", got.WorkerID)
	}
	replacement := NewResidentWorker("replacement-worker", WorkerDescriptor{RootActiveSessionID: "replacement", SessionFile: file, RootSessionID: &id}, "")
	replacement.route = WorkerRouteState{Connected: true, SessionReady: true}
	s.registry.Insert(replacement)
	if got := s.BindingTarget("old"); got != replacement {
		t.Fatalf("stale selector resolved to %v, want replacement", got)
	}
}

func TestRebindConnectionCountsAttachedAndUnattachedWithoutWaitingForSink(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "0")
	t.Setenv("BEEHIVE_OFFLINE", "0")
	t.Setenv("BEEHIVE_TELEMETRY", "1")
	sink := &blockingWakeSink{received: make(chan []telemetry.TelemetryEvent, 1), release: make(chan struct{})}
	defer close(sink.release)
	config := telemetry.NewTelemetryClientConfig("install")
	config.Sinks = []telemetry.TelemetrySink{sink}
	client := telemetry.NewTelemetryClient(config)
	s := &Supervisor{subscribers: NewSessionSubscribers(), telem: client, daemonEventCounts: NewDaemonEventCounts()}
	s.options.AgentDir = t.TempDir()
	resident := NewResidentWorker("current", WorkerDescriptor{}, "")
	attached := NewClientSubscriptions("client", 2)
	attached.Attach(s.subscribers, "old")
	done := make(chan struct{})
	go func() {
		s.RebindConnection("old", resident, attached)
		s.RebindConnection("unattached", resident, attached)
		sendDaemonEventSummary(client, s.daemonEventCounts)
		client.FlushWithoutWaiting()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("rebind waited for telemetry")
	}
	select {
	case events := <-sink.received:
		for _, event := range events {
			if event.Name == "daemon event" {
				if got := event.Properties["session_rebound_count"]; got != uint64(2) {
					t.Fatalf("rebound count = %v, want 2", got)
				}
				return
			}
		}
		t.Fatalf("missing daemon event summary: %v", events)
	case <-time.After(time.Second):
		t.Fatal("summary not delivered")
	}
}
