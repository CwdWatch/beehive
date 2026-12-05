package telemetry

import (
	"sync"
	"sync/atomic"
)

var versionValue atomic.Value
var versionOnce sync.Once

func init() { versionValue.Store("unknown") }

// SetVersion sets the product version stamped on telemetry. The first call wins.
func SetVersion(version string) { versionOnce.Do(func() { versionValue.Store(version) }) }

// Version returns the configured product version, or "unknown" before configuration.
func Version() string { return versionValue.Load().(string) }
