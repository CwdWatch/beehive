package telemetry

import "context"

// SinkOutcome reports the number of events consumed or best-effort dropped.
type SinkOutcome struct {
	Delivered int
	Dropped   int
}

// TelemetrySink is a best-effort destination for batches. Implementations
// receive the pseudonymous installation ID as sink-side identity.
type TelemetrySink interface {
	Send(context.Context, string, []TelemetryEvent) (SinkOutcome, error)
}
