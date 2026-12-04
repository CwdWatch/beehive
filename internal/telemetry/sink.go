package telemetry

import "context"

type SinkOutcome struct {
	Delivered int
	Dropped   int
}
type TelemetrySink interface {
	Send(context.Context, []TelemetryEvent) (SinkOutcome, error)
}
