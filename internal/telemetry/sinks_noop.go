package telemetry

import "context"

type NoopSink struct{}

func (NoopSink) Send(_ context.Context, _ string, events []TelemetryEvent) (SinkOutcome, error) {
	return SinkOutcome{Delivered: len(events)}, nil
}
