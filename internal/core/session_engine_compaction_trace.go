package core

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

var compactionTraceOnce sync.Once
var compactionTraceStarted time.Time
var compactionTraceFile *os.File
var compactionTraceStderr bool

// CompactionTrace emits opt-in phase timing to stderr or an append-only file.
func CompactionTrace(phase string, detail any) {
	compactionTraceOnce.Do(func() {
		compactionTraceStarted = time.Now()
		v, ok := os.LookupEnv("PA_COMPACTION_TRACE")
		if !ok {
			return
		}
		if v == "1" || v == "stderr" {
			compactionTraceStderr = true
			return
		}
		f, e := os.OpenFile(v, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if e == nil {
			compactionTraceFile = f
		}
	})
	if !compactionTraceStderr && compactionTraceFile == nil {
		return
	}
	line, _ := json.Marshal(map[string]any{"phase": phase, "elapsedMicros": time.Since(compactionTraceStarted).Microseconds(), "detail": detail})
	output := append([]byte("compaction-trace: "), line...)
	output = append(output, '\n')
	if compactionTraceStderr {
		_, _ = os.Stderr.Write(output)
	} else {
		_, _ = compactionTraceFile.Write(output)
	}
}
