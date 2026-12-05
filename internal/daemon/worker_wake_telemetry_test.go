package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/telemetry"
)

type blockingWakeSink struct {
	received chan []telemetry.TelemetryEvent
	release  chan struct{}
}

func (s *blockingWakeSink) Send(_ context.Context, _ string, events []telemetry.TelemetryEvent) (telemetry.SinkOutcome, error) {
	s.received <- events
	<-s.release
	return telemetry.SinkOutcome{Delivered: len(events)}, nil
}

func TestWakePauseCountReachesEndWithoutBlockingShutdown(t *testing.T) {
	sink := &blockingWakeSink{received: make(chan []telemetry.TelemetryEvent, 1), release: make(chan struct{})}
	defer close(sink.release)
	config := telemetry.NewTelemetryClientConfig("install")
	config.Sinks = []telemetry.TelemetrySink{sink}
	client := telemetry.NewTelemetryClient(config)
	sessionTelemetry := core.InstallSessionTelemetry(agent.NewAgent(agent.AgentOptions{}), &core.TelemetryWiring{Client: client}, nil, nil)
	engine, err := NewAgentSessionEngine(AgentEngineConfig{})
	if err != nil {
		t.Fatal(err)
	}
	engine.session = &core.SessionEngine{Telemetry: sessionTelemetry}
	inbox := core.NewMemorySessionInbox()
	inbox.Push(core.InboxNotice{Text: "unread"}, 1)
	engine.SetInbox(inbox)
	state := NewSessionCore("s")
	worker := &Worker{Core: state, Engine: engine}
	runner := TurnRunner{Worker: worker, Core: state, Mu: &worker.Mu}
	for i := 0; i < int(ignoredWakeLimit)+1; i++ {
		runner.countIgnoredWake()
	}
	done := make(chan struct{})
	go func() { engine.EndTelemetry(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown waited for telemetry delivery")
	}
	select {
	case events := <-sink.received:
		for _, event := range events {
			if event.Name == "agent session ended" {
				if got := event.Properties["background_wake_pause_count"]; got != uint64(1) {
					t.Fatalf("pause count = %v", got)
				}
				return
			}
		}
		t.Fatalf("missing session end: %v", events)
	case <-time.After(time.Second):
		t.Fatal("end event not delivered")
	}
}
