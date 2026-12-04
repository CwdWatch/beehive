package telemetry

import "context"

type NoopSink struct{}

func (NoopSink) Send(context.Context, []TelemetryEvent) (SinkOutcome, error) {
	return SinkOutcome{}, nil
}
