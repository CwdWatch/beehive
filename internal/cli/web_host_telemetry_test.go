package cli

import (
	"context"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/telemetry"
	"github.com/csmoke66/beehive/internal/web"
)

type blockingWebHostTelemetrySink struct {
	inner    *telemetry.MockSink
	started  chan struct{}
	release  chan struct{}
	finished chan struct{}
}

func (s *blockingWebHostTelemetrySink) Send(ctx context.Context, installID string, events []telemetry.TelemetryEvent) (telemetry.SinkOutcome, error) {
	select {
	case s.started <- struct{}{}:
	default:
	}
	select {
	case <-s.release:
	case <-ctx.Done():
		return telemetry.SinkOutcome{}, ctx.Err()
	}
	outcome, err := s.inner.Send(ctx, installID, events)
	select {
	case s.finished <- struct{}{}:
	default:
	}
	return outcome, err
}

func TestWebCredentialFlowTelemetryDoesNotWaitForSink(t *testing.T) {
	t.Setenv("BEEHIVE_OFFLINE", "0")
	t.Setenv("DO_NOT_TRACK", "0")
	t.Setenv("BEEHIVE_TELEMETRY", "1")
	sink := &blockingWebHostTelemetrySink{
		inner:    telemetry.NewMockSink(),
		started:  make(chan struct{}, 1),
		release:  make(chan struct{}),
		finished: make(chan struct{}, 1),
	}
	config := telemetry.NewTelemetryClientConfig("test-install")
	config.Sinks = []telemetry.TelemetrySink{sink}
	client := telemetry.NewTelemetryClient(config)
	host := NewCliWebHost(t.TempDir(), t.TempDir())
	host.telemetryClientFactory = func(string, string) *telemetry.TelemetryClient { return client }
	result := make(chan web.FlowOutcome, 1)
	go func() {
		result <- host.RunFlow(context.Background(), web.FlowRequest{Kind: "providerLogin", Provider: "missing"}, nil)
	}()

	select {
	case <-sink.started:
	case <-time.After(3 * time.Second):
		t.Fatal("telemetry worker did not reach the sink")
	}
	select {
	case got := <-result:
		if got.Kind != "error" {
			t.Fatalf("flow outcome = %q, want error", got.Kind)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("credential flow waited for the telemetry sink")
	}

	close(sink.release)
	select {
	case <-sink.finished:
	case <-time.After(3 * time.Second):
		t.Fatal("telemetry sink did not finish after release")
	}
	events := sink.inner.Events()
	if len(events) != 1 || events[0].Name != "web credential flow finished" {
		t.Fatalf("events = %#v", events)
	}
	for key, want := range map[string]string{"flow": "provider_login", "outcome": "error"} {
		got, ok := events[0].Properties.Get(key)
		if !ok || got != want {
			t.Errorf("property %q = %v, want %q", key, got, want)
		}
	}
}
