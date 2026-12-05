package telemetry

import (
	"sync"
	"sync/atomic"
)

const compiledVersion = "0.10.5"

var versionValue atomic.Value
var versionOnce sync.Once

func init() { versionValue.Store(compiledVersion) }

// SetVersion sets the product version stamped on telemetry. The first call wins.
func SetVersion(version string) { versionOnce.Do(func() { versionValue.Store(version) }) }

// Version returns the configured product version, or the compiled version before configuration.
func Version() string { return versionValue.Load().(string) }
