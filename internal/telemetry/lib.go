package telemetry

import "sync/atomic"

var versionValue atomic.Value

func init()               { versionValue.Store("unknown") }
func SetVersion(v string) { versionValue.Store(v) }
func Version() string     { return versionValue.Load().(string) }
