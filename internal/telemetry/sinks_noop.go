package telemetry

import "context"

type NoopSink struct{}

func (NoopSink) Send(context.Context, string, []TelemetryEvent) (SinkOutcome, error) {
	return SinkOutcome{Delivered: 0}, nil
}
